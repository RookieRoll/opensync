package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"opensync/internal/storage"
)

type fixedProvider struct {
	mounts []Mount
	err    error
	calls  int
}

func (p *fixedProvider) Mounts(ctx context.Context, engineID int64) ([]Mount, error) {
	p.calls++
	if p.err != nil {
		return nil, p.err
	}
	return p.mounts, nil
}

func localMount(t *testing.T, id int64, name string) (Mount, string) {
	t.Helper()
	root := t.TempDir()
	driver, err := storage.CreateDriver("local", storage.Config{"root_path": root})
	if err != nil {
		t.Fatalf("local driver: %v", err)
	}
	return Mount{ID: id, Name: name, DriverType: "local", Driver: driver, Config: storage.Config{"root_path": root}}, root
}

type trackedDriver struct {
	storage.Driver
	closed chan struct{}
}

func TestCancelledCopyCannotBeForgottenBeforeItExits(t *testing.T) {
	client := &InternalClient{tasks: make(map[string]*copyTask)}
	task := &copyTask{state: TaskCancelled, done: make(chan struct{})}
	client.tasks["copy"] = task
	if err := client.CopyTaskDelete(context.Background(), "copy"); err == nil {
		t.Fatal("forgot a copy whose goroutine is still running")
	}
	if err := client.CopyTaskClearSucceeded(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(client.tasks) != 1 {
		t.Fatal("bulk cleanup forgot an unfinished copy")
	}
	close(task.done)
	if err := client.CopyTaskDelete(context.Background(), "copy"); err != nil {
		t.Fatal(err)
	}
	if len(client.tasks) != 0 {
		t.Fatal("finished copy was not removed")
	}
}

func TestCancelWaitsForCopyGoroutine(t *testing.T) {
	cancelled := make(chan struct{})
	task := &copyTask{state: TaskRunning, done: make(chan struct{}), cancel: func() { close(cancelled) }}
	client := &InternalClient{tasks: map[string]*copyTask{"copy": task}}
	result := make(chan error, 1)
	go func() { result <- client.CopyTaskCancel(context.Background(), "copy") }()
	<-cancelled
	select {
	case err := <-result:
		t.Fatalf("cancel returned before the copy exited: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	task.update(TaskCancelled, 0, "cancelled", "")
	close(task.done)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not finish after the copy exited")
	}
}

func (d *trackedDriver) Close() error {
	close(d.closed)
	return nil
}

func TestInvalidatedClientClosesAfterActiveUsersFinish(t *testing.T) {
	mount, _ := localMount(t, 1, "disk")
	driver := &trackedDriver{Driver: mount.Driver, closed: make(chan struct{})}
	mount.Driver = driver
	registry := NewRegistry(&fixedProvider{mounts: []Mount{mount}})
	first, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	second, cancelSecond := context.WithCancel(context.Background())
	defer cancelSecond()
	row := Engine{ID: 1, Type: EngineTypeTaosync}
	client, err := registry.Client(first, row)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := registry.Client(second, row)
	if err != nil || shared != client {
		t.Fatalf("client was not shared: %v", err)
	}
	registry.Invalidate(row.ID)
	cancelFirst()
	select {
	case <-driver.closed:
		t.Fatal("invalidation closed an active connection")
	default:
	}
	cancelSecond()
	select {
	case <-driver.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("invalidated connection was not released")
	}
}

func TestRegistryCloseReleasesIdleClients(t *testing.T) {
	mount, _ := localMount(t, 1, "disk")
	driver := &trackedDriver{Driver: mount.Driver, closed: make(chan struct{})}
	mount.Driver = driver
	registry := NewRegistry(&fixedProvider{mounts: []Mount{mount}})
	if _, err := registry.Client(context.Background(), Engine{ID: 1, Type: EngineTypeTaosync}); err != nil {
		t.Fatal(err)
	}
	registry.Close()
	registry.Close()
	select {
	case <-driver.closed:
	default:
		t.Fatal("shutdown retained idle connection")
	}
}

func TestClientCloseWaitsForBackgroundCopies(t *testing.T) {
	mount, _ := localMount(t, 1, "disk")
	driver := &trackedDriver{Driver: mount.Driver, closed: make(chan struct{})}
	mount.Driver = driver
	client, err := NewInternalClient(context.Background(), Engine{ID: 1}, &fixedProvider{mounts: []Mount{mount}})
	if err != nil {
		t.Fatal(err)
	}
	task := &copyTask{done: make(chan struct{})}
	client.tasks["copy"] = task
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		client.Close()
	}()
	select {
	case <-driver.closed:
		t.Fatal("connection closed before background copy finished")
	case <-time.After(20 * time.Millisecond):
	}
	close(task.done)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("client did not close after copy finished")
	}
	select {
	case <-driver.closed:
	default:
		t.Fatal("client retained connection after copy finished")
	}
}

func TestSelectorPicksClientByEngineType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/me" {
			writer.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"code": 200, "data": map[string]any{"username": "remote"}})
	}))
	defer server.Close()

	mount, _ := localMount(t, 1, "disk")
	provider := &fixedProvider{mounts: []Mount{mount}}
	ctx := context.Background()

	external, err := New(ctx, Engine{ID: 4, URL: server.URL, Token: "t"}, provider)
	if err != nil {
		t.Fatalf("external engine: %v", err)
	}
	if external.User() != "remote" || external.OpenListID() != 4 {
		t.Fatalf("external client = %s %d", external.User(), external.OpenListID())
	}
	if _, err := external.RenameFile(ctx, "/a/b", "c"); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("external rename error = %v", err)
	}

	internal, err := New(ctx, Engine{ID: 5, Type: EngineTypeTaosync, URL: InternalURL, Protected: true}, provider)
	if err != nil {
		t.Fatalf("internal engine: %v", err)
	}
	if internal.User() != BuiltinUserName || internal.OpenListID() != 5 {
		t.Fatalf("internal client = %s %d", internal.User(), internal.OpenListID())
	}
	if !(Engine{Type: EngineTypeTaosync}).IsInternal() {
		t.Fatal("taosync engine must be internal")
	}
	if (Engine{}).Normalize().Type != EngineTypeOpenList {
		t.Fatal("default engine type must stay openlist")
	}
	if _, err := New(ctx, Engine{ID: 6, Type: "unknown"}, provider); err == nil {
		t.Fatal("unknown type must fail")
	}
	if _, err := New(ctx, Engine{ID: 7}, provider); err == nil {
		t.Fatal("missing url must fail")
	}
	if _, err := New(ctx, Engine{ID: 8, Type: EngineTypeTaosync}, nil); err == nil {
		t.Fatal("internal engine without a provider must fail")
	}
}

func TestInternalClientFilesystemAndTasks(t *testing.T) {
	first, firstRoot := localMount(t, 1, "alpha")
	second, secondRoot := localMount(t, 2, "beta")
	provider := &fixedProvider{mounts: []Mount{first, second}}
	client, err := NewInternalClient(context.Background(), Engine{ID: 1, Type: EngineTypeTaosync}, provider)
	if err != nil {
		t.Fatalf("internal client: %v", err)
	}
	ctx := context.Background()

	children, err := client.FilePathList(ctx, "/")
	if err != nil || len(children) != 2 || children[0].Path != "alpha" {
		t.Fatalf("root listing = %+v, %v", children, err)
	}

	if err := client.Mkdir(ctx, "/alpha/docs"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(firstRoot, "docs")); err != nil {
		t.Fatalf("mkdir did not create the directory: %v", err)
	}

	payload := bytes.Repeat([]byte("engine copy "), 5000)
	if err := os.WriteFile(filepath.Join(firstRoot, "docs", "file.bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	details, err := client.FileListDetail(ctx, "/alpha/docs", 0, 0, nil, "")
	if err != nil || len(details) != 1 {
		t.Fatalf("details = %+v, %v", details, err)
	}
	if detail := details["file.bin"]; detail.IsDir || *detail.Size != int64(len(payload)) || detail.Fingerprint == "" {
		t.Fatalf("file detail = %+v", detail)
	}
	fileDetail, err := client.FileDetail(ctx, "/alpha/docs", "file.bin")
	if err != nil || fileDetail == nil || *fileDetail.Size != int64(len(payload)) {
		t.Fatalf("file detail = %+v, %v", fileDetail, err)
	}
	if missing, err := client.FileDetail(ctx, "/alpha/docs", "nope.bin"); err != nil || missing != nil {
		t.Fatalf("missing detail = %+v, %v", missing, err)
	}

	taskID, err := client.CopyFile(ctx, "/alpha/docs", "/beta", "file.bin")
	if err != nil || taskID == "" {
		t.Fatalf("copy task = %q, %v", taskID, err)
	}
	if wait := client.WaitTask; wait == nil {
		t.Fatal("WaitTask must exist")
	}
	client.WaitTask(ctx, taskID, 10*time.Second)
	task, err := client.TaskInfo(ctx, taskID)
	if err != nil || task.State != TaskSucceeded || task.Progress != 100 {
		t.Fatalf("copy task = %+v, %v", task, err)
	}
	copied, err := os.ReadFile(filepath.Join(secondRoot, "file.bin"))
	if err != nil || !bytes.Equal(copied, payload) {
		t.Fatalf("copied bytes differ: %v", err)
	}

	moveID, err := client.MoveFile(ctx, "/alpha/docs", "/beta", "file.bin")
	if err != nil {
		t.Fatalf("move task: %v", err)
	}
	client.WaitTask(ctx, moveID, 10*time.Second)
	if _, err := os.Stat(filepath.Join(firstRoot, "docs", "file.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("move did not delete the source: %v", err)
	}

	done, err := client.CopyTaskDone(ctx)
	if err != nil || len(done) != 2 {
		t.Fatalf("done tasks = %+v, %v", done, err)
	}
	if undone, err := client.CopyTaskUnDone(ctx); err != nil || len(undone) != 0 {
		t.Fatalf("unfinished tasks = %+v, %v", undone, err)
	}
	if err := client.CopyTaskClearSucceeded(ctx); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if done, err := client.CopyTaskDone(ctx); err != nil || len(done) != 0 {
		t.Fatalf("cleared tasks = %+v, %v", done, err)
	}

	if err := client.DeleteFile(ctx, "/beta", []string{"file.bin"}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := client.DeleteFile(ctx, "/beta", []string{"file.bin"}); err != nil {
		t.Fatalf("repeated delete must be tolerated: %v", err)
	}
	if err := client.DeleteFile(ctx, "/alpha", nil); err != nil {
		// An empty name list must not touch anything, and the mount root itself
		// is still protected by name.
		t.Fatalf("empty delete = %v", err)
	}
	if err := client.DeleteFile(ctx, "/", []string{"alpha"}); err == nil {
		t.Fatal("deleting a mounted root must fail")
	}
	if _, err := client.RenameFile(ctx, "/alpha/docs", "docs2"); err == nil {
		t.Fatal("rename below a local mount must be rejected")
	}
	if err := client.CopyTaskRetry(ctx, taskID); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("retry error = %v", err)
	}
}

func TestInternalClientCancelsTask(t *testing.T) {
	mount, root := localMount(t, 1, "slow")
	provider := &fixedProvider{mounts: []Mount{mount}}
	client, err := NewInternalClient(context.Background(), Engine{ID: 1, Type: EngineTypeTaosync}, provider)
	if err != nil {
		t.Fatalf("internal client: %v", err)
	}
	ctx := context.Background()
	payload := bytes.Repeat([]byte("x"), 4*1024*1024)
	if err := os.WriteFile(filepath.Join(root, "big.bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	taskID, err := client.CopyFile(ctx, "/slow", "/slow", "big.bin")
	if err != nil {
		t.Fatalf("copy task: %v", err)
	}
	_ = client.CopyTaskCancel(ctx, taskID)
	client.WaitTask(ctx, taskID, 10*time.Second)
	task, err := client.TaskInfo(ctx, taskID)
	if err != nil {
		t.Fatalf("task info: %v", err)
	}
	if task.State != TaskSucceeded && task.State != TaskCancelled {
		t.Fatalf("cancelled task state = %d (%s)", task.State, task.Error)
	}
	if task.State == TaskCancelled {
		if _, err := os.Stat(filepath.Join(root, "big.bin")); err != nil {
			t.Fatalf("source must survive a cancelled copy: %v", err)
		}
	}
}

func TestInternalClientWiresCryptMount(t *testing.T) {
	backing, root := localMount(t, 1, "disk")
	crypt := Mount{
		ID:            2,
		Name:          "vault",
		DriverType:    "crypt",
		TargetMountID: 1,
		TargetPath:    "/vault",
		Passphrase:    "engine crypt passphrase",
	}
	provider := &fixedProvider{mounts: []Mount{crypt, backing}}
	client, err := NewInternalClient(context.Background(), Engine{ID: 1, Type: EngineTypeTaosync}, provider)
	if err != nil {
		t.Fatalf("internal client: %v", err)
	}
	ctx := context.Background()
	if err := client.Mkdir(ctx, "/vault/docs"); err != nil {
		t.Fatalf("mkdir through crypt: %v", err)
	}
	rows, err := os.ReadDir(filepath.Join(root, "vault", "docs"))
	if err != nil || len(rows) != 0 {
		t.Fatalf("crypt directory listing = %v, %v", rows, err)
	}
	if children, err := client.FilePathList(ctx, "/vault"); err != nil || len(children) != 1 || children[0].Path != "docs" {
		t.Fatalf("crypt children = %+v, %v", children, err)
	}
	taskID, err := client.CopyFile(ctx, "/disk", "/vault/docs", "missing.bin")
	if err != nil {
		t.Fatalf("copy task: %v", err)
	}
	client.WaitTask(ctx, taskID, 10*time.Second)
	if task, err := client.TaskInfo(ctx, taskID); err != nil || task.State != TaskFailed {
		t.Fatalf("copy of a missing file = %+v, %v", task, err)
	}

	// A crypt mount whose backing driver is unusable stays visible.
	broken := Mount{ID: 3, Name: "broken-vault", DriverType: "crypt", TargetMountID: 99, TargetPath: "/x", Passphrase: "p"}
	providerB := &fixedProvider{mounts: []Mount{broken}}
	clientB, err := NewInternalClient(context.Background(), Engine{ID: 1, Type: EngineTypeTaosync}, providerB)
	if err != nil {
		t.Fatalf("broken client: %v", err)
	}
	if _, err := clientB.FilePathList(ctx, "/broken-vault"); err == nil {
		t.Fatal("an unusable crypt mount must report an error only when used")
	}
	if children, err := clientB.FilePathList(ctx, "/"); err != nil || len(children) != 1 {
		t.Fatalf("root listing with a broken mount = %+v, %v", children, err)
	}
}

func TestRegistryCachesAndInvalidates(t *testing.T) {
	mount, _ := localMount(t, 1, "alpha")
	provider := &fixedProvider{mounts: []Mount{mount}}
	registry := NewRegistry(provider)
	ctx := context.Background()
	row := Engine{ID: 9, Type: EngineTypeTaosync}
	first, err := registry.Client(ctx, row)
	if err != nil {
		t.Fatalf("registry client: %v", err)
	}
	second, err := registry.Client(ctx, row)
	if err != nil || first != second {
		t.Fatalf("client was not cached: %v", err)
	}
	if provider.calls != 1 {
		t.Fatalf("mounts loaded %d times, want 1", provider.calls)
	}
	registry.Invalidate(9)
	third, err := registry.Client(ctx, row)
	if err != nil || third == first {
		t.Fatalf("invalidate did not rebuild the client: %v", err)
	}
	if provider.calls != 2 {
		t.Fatalf("mounts loaded %d times after invalidation, want 2", provider.calls)
	}
}

func TestCopyConcurrencyValidation(t *testing.T) {
	for _, value := range []int{0, -1, 101} {
		if _, err := ValidateCopyConcurrency(value); err == nil {
			t.Fatalf("concurrency %d must be rejected", value)
		}
	}
	for _, value := range []int{1, 5, 100} {
		if got, err := ValidateCopyConcurrency(value); err != nil || got != value {
			t.Fatalf("concurrency %d = %d, %v", value, got, err)
		}
	}
	limiter := NewCopyLimiter(2)
	if !limiter.TryAcquire() || !limiter.TryAcquire() {
		t.Fatal("limiter refused a free slot")
	}
	if limiter.TryAcquire() {
		t.Fatal("limiter granted too many slots")
	}
	limiter.Release()
	if !limiter.TryAcquire() {
		t.Fatal("limiter did not reuse a released slot")
	}
	if err := limiter.SetLimit(99); err != nil || limiter.Limit() != 99 {
		t.Fatalf("set limit = %d, %v", limiter.Limit(), err)
	}
	if err := limiter.SetLimit(0); err == nil {
		t.Fatal("invalid limit must be rejected")
	}
	if strings.TrimSpace(Engine{}.Normalize().Type) != "openlist" {
		t.Fatal("normalized type")
	}
}
