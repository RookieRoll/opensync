package sync

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"opensync/internal/engine"
	"opensync/internal/openlist"
	"opensync/internal/storage"
)

type fixedProvider struct {
	mounts []engine.Mount
}

func (p *fixedProvider) Mounts(ctx context.Context, engineID int64) ([]engine.Mount, error) {
	return p.mounts, nil
}

// localMount returns a built-in engine mount backed by a real temporary directory.
func localMount(t *testing.T, id int64, name, root string) engine.Mount {
	t.Helper()
	if root == "" {
		root = t.TempDir()
	}
	driver, err := storage.CreateDriver("local", storage.Config{"root_path": root})
	if err != nil {
		t.Fatalf("local driver: %v", err)
	}
	return engine.Mount{ID: id, Name: name, DriverType: "local", Driver: driver,
		Config: storage.Config{"root_path": root}}
}

// cryptMount returns a plaintext view of a subtree of a local mount. The engine
// builds the driver itself from the backing mount and the recovered key.
func cryptMount(t *testing.T, id int64, name string, target engine.Mount, passphrase string) engine.Mount {
	t.Helper()
	return engine.Mount{ID: id, Name: name, DriverType: "crypt", Config: storage.Config{"target_path": "/"},
		TargetMountID: target.ID, TargetPath: "/", Passphrase: passphrase}
}

// newEngine builds the built-in engine client over the given mounts.
func newEngine(t *testing.T, mounts ...engine.Mount) *engine.InternalClient {
	t.Helper()
	client, err := engine.New(context.Background(),
		engine.Engine{ID: 1, Type: engine.EngineTypeTaosync, URL: engine.InternalURL, Protected: true},
		&fixedProvider{mounts: mounts})
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	built, ok := client.(*engine.InternalClient)
	if !ok {
		t.Fatalf("built-in engine returned %T", client)
	}
	return built
}

func writeFile(t *testing.T, path string, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func removeFile(path string) error { return os.Remove(path) }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// recorder is the caller side of a run: it holds the reported items and the source
// view a successful run commits, the way the job layer does. It is the only writer
// a run has.
type recorder struct {
	mutex gosync.Mutex
	items []Item
	// reported keeps every record the run handed over, in order, independent of
	// the Result the run returns.
	reported    []Item
	status      int
	statusByID  map[int64]int
	snapshot    Snapshot
	retries     map[int64]retryOutcome
	now         func() time.Time
	concurrency int
	timeout     time.Duration
	// watch and violations turn on the "no write while a transfer is in flight" check.
	watch      *spy
	violations *int32
}

type retryOutcome struct {
	Status int
	Reason *Error
}

func (r *recorder) task(taskID int64) Task {
	if r.now == nil {
		r.now = time.Now
	}
	quota, limit := r.concurrency, r.timeout
	if quota <= 0 {
		quota = 2
	}
	if limit <= 0 {
		// Functional fixtures exercise real temporary filesystems. Deadline behavior
		// is tested separately with an explicit timeout and a controlled clock.
		limit = time.Minute
	}
	return Task{TaskID: taskID, Concurrency: quota, PollInterval: 2 * time.Millisecond, Timeout: limit,
		Now: r.now, Report: r.report, Snapshot: func() (Snapshot, error) { return r.snapshotValue(), nil }}
}

func (r *recorder) report(item Item) error {
	if r.watch != nil && item.Status == StatusSuccess && !item.IsPath &&
		(item.Type == TypeCopy || item.Type == TypeMove) && !r.watch.transferFinished(path.Base(item.Name())) {
		*r.violations = *r.violations + 1
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.items = append(r.items, item)
	r.reported = append(r.reported, item)
	return nil
}

func (r *recorder) snapshotValue() Snapshot {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.snapshot
}

// run executes one run and applies what the job layer would: the task status and the
// committed source view.
func (r *recorder) run(ctx context.Context, runner *Runner, taskID int64) (Result, error) {
	result, err := runner.Run(ctx, r.task(taskID))
	if err != nil {
		return result, err
	}
	r.mutex.Lock()
	r.status = result.Status
	if r.statusByID == nil {
		r.statusByID = map[int64]int{}
	}
	r.statusByID[taskID] = result.Status
	r.items = append([]Item(nil), result.Items...)
	if result.Status == TaskSuccess && result.SourceScanComplete {
		r.snapshot = Snapshot{Entries: result.SourceEntries, Initialized: true,
			FullScanTime: r.snapshot.FullScanTime}
		if result.FullScan {
			r.snapshot.FullScanTime = r.now().Unix()
		}
	}
	r.mutex.Unlock()
	return result, nil
}

// reportedItems returns everything the run reported, in order.
func (r *recorder) reportedItems() []Item {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return append([]Item(nil), r.reported...)
}

// statusOf reports the status the caller stored for one task.
func (r *recorder) statusOf(taskID int64) int {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.statusByID[taskID]
}

func (r *recorder) recorded() []Item {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return append([]Item(nil), r.items...)
}

func (r *recorder) retryStatus(id int64) int {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.retries[id].Status
}

func (r *recorder) retryReason(id int64) *Error {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.retries[id].Reason
}

// testRunner wires a runner over the real built-in engine and a recording caller.
func testRunner(t *testing.T, client engine.Client, job Job) (*Runner, *recorder) {
	t.Helper()
	if job.Exclude == nil {
		job.Exclude = &Exclude{}
	}
	return &Runner{Job: job, Client: client, Cache: NewDirectoryCache(nil)}, &recorder{}
}

// spy wraps a client and records listing count, copy parallelism and injected
// copy failures. It is the only stand-in for an engine: everything else is real.
type spy struct {
	engine.Client

	mutex       gosync.Mutex
	active      int
	done        map[string]bool
	nameOfTask  map[string]string
	finished    map[string]bool
	listCalls   int
	copyCalls   int
	inFlight    int
	maxInFlight int
	failNames   map[string]int
	onCopy      func(name string)
	onDetail    func(directory, name string) (*openlist.Detail, error)
}

func (s *spy) Resolve(value string) (engine.Mount, string, error) {
	if resolver, ok := s.Client.(mountResolver); ok {
		return resolver.Resolve(value)
	}
	return engine.Mount{}, "", Errorf(CodeScanError, "no resolver")
}

func (s *spy) FileListDetail(ctx context.Context, value string, useCache int, scanInterval time.Duration,
	spec openlist.Matcher, rootPath string) (map[string]openlist.Detail, error) {
	s.mutex.Lock()
	s.listCalls++
	s.mutex.Unlock()
	return s.Client.FileListDetail(ctx, value, useCache, scanInterval, spec, rootPath)
}

func (s *spy) FileDetail(ctx context.Context, directory, name string) (*openlist.Detail, error) {
	if s.onDetail != nil {
		if detail, err := s.onDetail(directory, name); detail != nil || err != nil {
			return detail, err
		}
	}
	return s.Client.FileDetail(ctx, directory, name)
}

func (s *spy) CopyFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error) {
	s.mutex.Lock()
	s.copyCalls++
	s.inFlight++
	if s.inFlight > s.maxInFlight {
		s.maxInFlight = s.inFlight
	}
	s.active++
	fail := 0
	if s.failNames != nil {
		fail = s.failNames[name]
		if fail > 0 {
			s.failNames[name] = fail - 1
		}
	}
	hook := s.onCopy
	s.mutex.Unlock()
	defer func() {
		s.mutex.Lock()
		s.inFlight--
		s.mutex.Unlock()
	}()
	if hook != nil {
		hook(name)
	}
	if fail > 0 {
		return "", &Error{Code: CodeScanError, Params: []string{"injected"}}
	}
	id, err := s.Client.CopyFile(ctx, sourceDir, destinationDir, name)
	if err == nil && id != "" {
		s.mutex.Lock()
		if s.nameOfTask == nil {
			s.nameOfTask = map[string]string{}
		}
		s.nameOfTask[id] = name
		s.mutex.Unlock()
	}
	return id, err
}

// retire ends one in-flight transfer once the engine reports a terminal state.
func (s *spy) retire(taskID string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.done == nil {
		s.done = map[string]bool{}
	}
	if s.done[taskID] {
		return
	}
	s.done[taskID] = true
	if s.active > 0 {
		s.active--
	}
	if name, ok := s.nameOfTask[taskID]; ok {
		if s.finished == nil {
			s.finished = map[string]bool{}
		}
		s.finished[name] = true
	}
}

// transferFinished reports whether the copy of one file reached a terminal state.
func (s *spy) transferFinished(name string) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.finished[name]
}

func (s *spy) liveCopies() int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.active
}

func (s *spy) TaskInfo(ctx context.Context, taskID string) (openlist.Task, error) {
	info, err := s.Client.TaskInfo(ctx, taskID)
	if err == nil {
		switch info.State {
		case engine.TaskSucceeded, engine.TaskCancelled, engine.TaskFailed:
			s.retire(taskID)
		}
	}
	return info, err
}

func (s *spy) CopyTaskDelete(ctx context.Context, taskID string) error {
	s.retire(taskID)
	return s.Client.CopyTaskDelete(ctx, taskID)
}

func (s *spy) CopyTaskCancel(ctx context.Context, taskID string) error {
	s.retire(taskID)
	return s.Client.CopyTaskCancel(ctx, taskID)
}

func (s *spy) counts() (lists, copies, peak int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.listCalls, s.copyCalls, s.maxInFlight
}

func names(items []Item) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Name())
	}
	return out
}

func codes(items []Item) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item.Reason != nil {
			out = append(out, item.Reason.Code)
		}
	}
	return out
}

func joined(values []string) string { return strings.Join(values, ",") }
