package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"opensync/internal/openlist"
	"opensync/internal/storage"
)

// Task states reported by both engines (the frozen AList numbering).
const (
	TaskWaiting   = 0
	TaskRunning   = 1
	TaskSucceeded = 2
	TaskCancelled = 4
	TaskFailed    = 7
)

// InternalClient serves taosync://internal from the storage drivers.
type InternalClient struct {
	engine   Engine
	mounts   map[string]Mount
	order    []string
	waitGate openlist.IntervalGate

	mutex sync.Mutex
	tasks map[string]*copyTask
}

type copyTask struct {
	rapidUpload bool
	id          string
	name        string
	source      string
	destination string
	deleteAfter bool

	mutex    sync.Mutex
	state    int
	progress float64
	status   string
	err      string
	cancel   context.CancelFunc
	done     chan struct{}
}

// NewInternalClient loads the storage directories of one engine. A bad or
// offline mount stays visible and repairable without blocking healthy mounts.
func NewInternalClient(ctx context.Context, row Engine, provider MountProvider) (*InternalClient, error) {
	if provider == nil {
		return nil, errors.New("the built-in engine needs a mount provider")
	}
	rows, err := provider.Mounts(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	client := &InternalClient{engine: row, mounts: map[string]Mount{}, tasks: map[string]*copyTask{}}
	// Physical drivers come first: a crypt view shares its backing driver's
	// credentials, connections and locks.
	ordered := append([]Mount(nil), rows...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].DriverType != "crypt" && ordered[j].DriverType == "crypt"
	})
	byID := map[int64]Mount{}
	for _, mount := range ordered {
		installed := mount
		if installed.DriverType == "crypt" {
			target, ok := byID[installed.TargetMountID]
			if !ok || target.DriverType == "crypt" || target.Driver == nil {
				installed.Driver = nil
				installed.DriverError = errors.New("encryption target directory is unavailable")
			} else {
				driver, err := storage.NewCryptDriver(target.Driver, installed.TargetPath, installed.Passphrase,
					installed.EncryptDirNames, strconv.FormatInt(row.ID, 10)+":"+strconv.FormatInt(target.ID, 10))
				if err != nil {
					installed.Driver = nil
					installed.DriverError = err
				} else {
					installed.Driver = driver
				}
			}
		}
		if installed.CopyConcurrency <= 0 {
			installed.CopyConcurrency = DefaultCopyConcurrency
		}
		client.mounts[installed.Name] = installed
		byID[installed.ID] = installed
		client.order = append(client.order, installed.Name)
	}
	sort.Strings(client.order)
	return client, nil
}

// Close releases physical mount connections. Crypt views share these drivers.
func (c *InternalClient) Close() error {
	c.mutex.Lock()
	tasks := make([]*copyTask, 0, len(c.tasks))
	for _, task := range c.tasks {
		tasks = append(tasks, task)
	}
	c.mutex.Unlock()
	for _, task := range tasks {
		<-task.done
	}
	var result error
	for _, mount := range c.mounts {
		if closer, ok := mount.Driver.(io.Closer); ok {
			result = errors.Join(result, closer.Close())
		}
	}
	return result
}

// User reports the built-in engine's display name.
func (c *InternalClient) User() string { return BuiltinUserName }

// AlistID keeps the persisted engine id available under the historical name.
func (c *InternalClient) AlistID() int64 { return c.engine.ID }

// CheckWait spaces requests that share one top-level directory.
func (c *InternalClient) CheckWait(ctx context.Context, value string, scanInterval time.Duration) {
	if scanInterval <= 0 {
		return
	}
	normalized, err := storage.NormalizePath(value, true)
	if err != nil {
		return
	}
	root := "/"
	if trimmed := strings.Trim(normalized, "/"); trimmed != "" {
		root = strings.SplitN(trimmed, "/", 2)[0]
	}
	c.waitGate.Wait(ctx, root, scanInterval)
}

// Resolve maps a virtual path to its mount and driver-relative path.
func (c *InternalClient) Resolve(value string) (Mount, string, error) {
	normalized, err := storage.NormalizePath(value, false)
	if err != nil {
		return Mount{}, "", err
	}
	parts := strings.SplitN(strings.Trim(normalized, "/"), "/", 2)
	mount, ok := c.mounts[parts[0]]
	if !ok {
		return Mount{}, "", fmt.Errorf("%w: storage directory not found: %s", fs.ErrNotExist, parts[0])
	}
	relative := "/"
	if len(parts) > 1 {
		relative = "/" + parts[1]
	}
	return mount, relative, nil
}

func driverOf(mount Mount) (storage.Driver, error) {
	if mount.Driver != nil {
		return mount.Driver, nil
	}
	detail := "driver could not be initialized"
	if mount.DriverError != nil {
		detail = mount.DriverError.Error()
	}
	return nil, fmt.Errorf("storage directory '%s' is unavailable: %s", mount.Name, detail)
}

func (c *InternalClient) entries(ctx context.Context, value string, details bool) ([]storage.Entry, error) {
	normalized, err := storage.NormalizePath(value, true)
	if err != nil {
		return nil, err
	}
	if normalized == "/" {
		out := make([]storage.Entry, 0, len(c.order))
		for _, name := range c.order {
			out = append(out, storage.Entry{Name: name, IsDir: true})
		}
		return out, nil
	}
	mount, relative, err := c.Resolve(normalized)
	if err != nil {
		return nil, err
	}
	driver, err := driverOf(mount)
	if err != nil {
		return nil, err
	}
	rows, err := driver.List(ctx, relative, details)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: directory not found: %s", fs.ErrNotExist, normalized)
		}
		return nil, err
	}
	return rows, nil
}

// FileListDetail returns the driver metadata in the frozen shape.
func (c *InternalClient) FileListDetail(ctx context.Context, value string, useCache int, scanInterval time.Duration, spec openlist.Matcher, rootPath string) (map[string]openlist.Detail, error) {
	c.CheckWait(ctx, value, scanInterval)
	rows, err := c.entries(ctx, value, true)
	if err != nil {
		return nil, err
	}
	result := make(map[string]openlist.Detail, len(rows))
	for _, row := range rows {
		key := row.Name
		if row.IsDir {
			key += "/"
		}
		detail := openlist.Detail{
			Name:          row.Name,
			IsDir:         row.IsDir,
			Fingerprint:   row.Fingerprint,
			CreatedAt:     row.CreatedAt,
			ModifiedAt:    row.ModifiedAt,
			SHA1:          row.SHA1,
			ContentHashes: row.ContentHashes,
		}
		if !row.IsDir {
			size := row.SizeOrZero()
			detail.Size = &size
		}
		result[key] = detail
	}
	if spec != nil && len(result) > 0 {
		root := rootPath
		if root == "" {
			root = value
		}
		root = strings.Trim(storage.MustNormalize(root), "/")
		current := strings.Trim(storage.MustNormalize(value), "/")
		base := current
		if current == root {
			base = ""
		} else if strings.HasPrefix(current, root+"/") {
			base = strings.TrimPrefix(current, root+"/")
		}
		filtered := make(map[string]openlist.Detail, len(result))
		for key, detail := range result {
			candidate := strings.Trim(strings.Join([]string{base, key}, "/"), "/")
			if spec.MatchFile(candidate) {
				continue
			}
			filtered[key] = detail
		}
		result = filtered
	}
	return result, nil
}

// FileList returns the legacy name -> size shape.
func (c *InternalClient) FileList(ctx context.Context, value string, useCache int, scanInterval time.Duration, spec openlist.Matcher, rootPath string) (map[string]any, error) {
	details, err := c.FileListDetail(ctx, value, useCache, scanInterval, spec, rootPath)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(details))
	for key, detail := range details {
		if detail.IsDir {
			out[key] = map[string]any{}
			continue
		}
		var size int64
		if detail.Size != nil {
			size = *detail.Size
		}
		out[key] = size
	}
	return out, nil
}

// FilePathList returns the child directories of path.
func (c *InternalClient) FilePathList(ctx context.Context, value string) ([]openlist.PathRef, error) {
	rows, err := c.entries(ctx, value, false)
	if err != nil {
		return nil, err
	}
	out := make([]openlist.PathRef, 0, len(rows))
	for _, row := range rows {
		if row.IsDir {
			out = append(out, openlist.PathRef{Path: row.Name})
		}
	}
	return out, nil
}

// FileDetail describes one file, or nil when it is missing or a directory.
func (c *InternalClient) FileDetail(ctx context.Context, directory, name string) (*openlist.Detail, error) {
	full, err := storage.ChildPath(directory, name)
	if err != nil {
		return nil, err
	}
	mount, relative, err := c.Resolve(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	driver, err := driverOf(mount)
	if err != nil {
		return nil, err
	}
	entry, err := driver.FileMetadata(ctx, relative)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, storage.ErrIsDir) {
			return nil, nil
		}
		return nil, err
	}
	size := entry.SizeOrZero()
	return &openlist.Detail{
		Name:          name,
		IsDir:         false,
		Size:          &size,
		Fingerprint:   entry.Fingerprint,
		SHA1:          entry.SHA1,
		ContentHashes: entry.ContentHashes,
	}, nil
}

// Mkdir creates one directory below a mount root.
func (c *InternalClient) Mkdir(ctx context.Context, value string) error {
	c.CheckWait(ctx, value, 0)
	normalized, err := storage.NormalizePath(value, true)
	if err != nil {
		return err
	}
	mount, relative, err := c.Resolve(normalized)
	if err != nil {
		return err
	}
	if relative == "/" {
		return nil
	}
	driver, err := driverOf(mount)
	if err != nil {
		return err
	}
	return driver.Mkdir(ctx, relative)
}

// DeleteFile removes names inside path. A repeated delete is not an error.
func (c *InternalClient) DeleteFile(ctx context.Context, value string, names []string) error {
	c.CheckWait(ctx, value, 0)
	for _, name := range names {
		full, err := storage.ChildPath(value, name)
		if err != nil {
			return err
		}
		mount, relative, err := c.Resolve(full)
		if err != nil {
			return err
		}
		if relative == "/" {
			return errors.New("a mounted storage root cannot be deleted by a job")
		}
		driver, err := driverOf(mount)
		if err != nil {
			return err
		}
		if err := driver.Delete(ctx, relative); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// CopyFile starts a server-side-less copy task and returns its id.
func (c *InternalClient) CopyFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error) {
	return c.startCopy(sourceDir, destinationDir, name, false)
}

// MoveFile starts a copy task that deletes the source when it completes.
func (c *InternalClient) MoveFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error) {
	return c.startCopy(sourceDir, destinationDir, name, true)
}

// RelocateFile requires a backend with a native move.
func (c *InternalClient) RelocateFile(ctx context.Context, source, destination string) (string, error) {
	sourcePath, err := storage.NormalizePath(source, false)
	if err != nil {
		return "", err
	}
	destinationPath, err := storage.NormalizePath(destination, false)
	if err != nil {
		return "", err
	}
	for _, value := range []string{sourcePath, destinationPath} {
		mount, relative, err := c.Resolve(value)
		if err != nil {
			return "", err
		}
		driver, err := driverOf(mount)
		if err != nil {
			return "", err
		}
		if _, ok := driver.(storage.Relocator); !ok || relative == "/" {
			return "", errors.New("native moves require a path below a supported storage root")
		}
	}
	return c.startRelocate(sourcePath, destinationPath)
}

// RenameFile renames one entry through the native relocate path.
func (c *InternalClient) RenameFile(ctx context.Context, value, name string) (string, error) {
	parent, _ := storage.SplitPath(value)
	target, err := storage.ChildPath(parent, name)
	if err != nil {
		return "", err
	}
	return c.RelocateFile(ctx, value, target)
}

func (c *InternalClient) startCopy(sourceDir, destinationDir, name string, deleteSource bool) (string, error) {
	source, err := storage.ChildPath(sourceDir, name)
	if err != nil {
		return "", err
	}
	destination, err := storage.ChildPath(destinationDir, name)
	if err != nil {
		return "", err
	}
	return c.enqueue(source, destination, deleteSource, false)
}

func (c *InternalClient) startRelocate(source, destination string) (string, error) {
	return c.enqueue(source, destination, true, true)
}

func (c *InternalClient) enqueue(source, destination string, deleteSource, nativeOnly bool) (string, error) {
	if _, _, err := c.Resolve(source); err != nil {
		return "", err
	}
	if _, _, err := c.Resolve(destination); err != nil {
		return "", err
	}
	task := &copyTask{
		id:          randomID(),
		name:        fmt.Sprintf("copy [%s](/x) to [%s](/y)", path.Base(source), path.Dir(destination)),
		source:      source,
		destination: destination,
		deleteAfter: deleteSource,
		state:       TaskWaiting,
		status:      "waiting",
		done:        make(chan struct{}),
	}
	c.mutex.Lock()
	c.tasks[task.id] = task
	c.mutex.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	task.mutex.Lock()
	task.cancel = cancel
	task.mutex.Unlock()
	go c.run(ctx, task, nativeOnly)
	return task.id, nil
}

func (c *InternalClient) run(ctx context.Context, task *copyTask, nativeOnly bool) {
	defer close(task.done)
	defer task.cancelIfSet()
	task.update(TaskRunning, 0, "copying", "")
	sourceMount, sourceRelative, err := c.Resolve(task.source)
	if err != nil {
		task.fail(err)
		return
	}
	destinationMount, destinationRelative, err := c.Resolve(task.destination)
	if err != nil {
		task.fail(err)
		return
	}
	sourceDriver, err := driverOf(sourceMount)
	if err != nil {
		task.fail(err)
		return
	}
	destinationDriver, err := driverOf(destinationMount)
	if err != nil {
		task.fail(err)
		return
	}
	progress := func(fraction float64) {
		task.update(TaskRunning, fraction*100, "copying", "")
	}
	if nativeOnly {
		relocator, ok := sourceDriver.(storage.Relocator)
		if !ok {
			task.fail(errors.New("native moves require a path below a supported storage root"))
			return
		}
		if err := relocator.Move(ctx, sourceRelative, destinationRelative, nil, progress); err != nil {
			task.fail(err)
			return
		}
		task.update(TaskSucceeded, 100, "done", "")
		return
	}
	var size *int64
	if entry, metaErr := sourceDriver.FileMetadata(ctx, sourceRelative); metaErr == nil && !entry.IsDir {
		value := entry.SizeOrZero()
		size = &value
	}
	rapid, err := storage.CopyResult(ctx, sourceDriver, sourceRelative, destinationDriver, destinationRelative, size, progress)
	if err != nil {
		task.fail(err)
		return
	}
	task.mutex.Lock()
	task.rapidUpload = rapid
	task.mutex.Unlock()
	if task.deleteAfter {
		if err := sourceDriver.Delete(ctx, sourceRelative); err != nil {
			task.fail(err)
			return
		}
	}
	task.update(TaskSucceeded, 100, "done", "")
}

func (t *copyTask) report() openlist.Task {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	return openlist.Task{
		ID:          t.id,
		Name:        t.name,
		State:       t.state,
		Status:      t.status,
		Progress:    t.progress,
		Error:       t.err,
		RapidUpload: t.state == TaskSucceeded && t.rapidUpload,
	}
}

func (t *copyTask) update(state int, progress float64, status, message string) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	t.state = state
	t.progress = progress
	t.status = status
	if message != "" {
		t.err = message
	}
}

func (t *copyTask) fail(err error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	if errors.Is(err, storage.ErrCancelled) || errors.Is(err, context.Canceled) {
		t.state, t.status = TaskCancelled, "cancelled"
		return
	}
	t.state, t.status, t.err = TaskFailed, "failed", err.Error()
}

func (t *copyTask) cancelIfSet() {
	t.mutex.Lock()
	cancel := t.cancel
	t.mutex.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (t *copyTask) cancelled() bool {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	return t.state == TaskCancelled
}

// TaskInfo returns one task.
func (c *InternalClient) TaskInfo(ctx context.Context, taskID string) (openlist.Task, error) {
	task, err := c.task(taskID)
	if err != nil {
		return openlist.Task{}, err
	}
	return task.report(), nil
}

func (c *InternalClient) task(taskID string) (*copyTask, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	task, ok := c.tasks[taskID]
	if !ok {
		return nil, fmt.Errorf("%w: 404 internal copy task not found", fs.ErrNotExist)
	}
	return task, nil
}

// CopyTaskDone lists finished tasks.
func (c *InternalClient) CopyTaskDone(ctx context.Context) ([]openlist.Task, error) {
	return c.filterTasks(func(state int) bool {
		return state == TaskSucceeded || state == TaskCancelled || state == TaskFailed
	}), nil
}

// CopyTaskUnDone lists unfinished tasks.
func (c *InternalClient) CopyTaskUnDone(ctx context.Context) ([]openlist.Task, error) {
	return c.filterTasks(func(state int) bool {
		return state == TaskWaiting || state == TaskRunning
	}), nil
}

func (c *InternalClient) filterTasks(keep func(state int) bool) []openlist.Task {
	c.mutex.Lock()
	tasks := make([]*copyTask, 0, len(c.tasks))
	for _, task := range c.tasks {
		tasks = append(tasks, task)
	}
	c.mutex.Unlock()
	out := make([]openlist.Task, 0, len(tasks))
	for _, task := range tasks {
		report := task.report()
		if keep(report.State) {
			out = append(out, report)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// CopyTaskRetry is not supported by the built-in engine: a copy task is local
// and a caller restarts it through CopyFile.
func (c *InternalClient) CopyTaskRetry(ctx context.Context, taskID string) error {
	return fmt.Errorf("%w: internal copy tasks are restarted by the caller", ErrNotImplemented)
}

// CopyTaskClearSucceeded drops finished tasks.
func (c *InternalClient) CopyTaskClearSucceeded(ctx context.Context) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for id, task := range c.tasks {
		select {
		case <-task.done:
			delete(c.tasks, id)
		default:
		}
	}
	return nil
}

// CopyTaskDelete forgets one finished task.
func (c *InternalClient) CopyTaskDelete(ctx context.Context, taskID string) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if task, ok := c.tasks[taskID]; ok {
		select {
		case <-task.done:
			delete(c.tasks, taskID)
		default:
			return errors.New("a running internal copy task cannot be deleted")
		}
	}
	return nil
}

// CopyTaskCancel stops a running task and keeps its record for inspection.
func (c *InternalClient) CopyTaskCancel(ctx context.Context, taskID string) error {
	task, err := c.task(taskID)
	if err != nil {
		return err
	}
	task.cancelIfSet()
	select {
	case <-task.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitTask blocks until a task settles or the timeout elapses.
func (c *InternalClient) WaitTask(ctx context.Context, taskID string, timeout time.Duration) {
	task, err := c.task(taskID)
	if err != nil {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-task.done:
	case <-timer.C:
	case <-ctx.Done():
	}
}

func randomID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buffer)
}
