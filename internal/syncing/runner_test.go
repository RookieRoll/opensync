package syncing

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"opensync/internal/config"
	"opensync/internal/engine"
	"opensync/internal/jobs"
	"opensync/internal/repository"
	"opensync/internal/storage"
)

// localMount builds a local mount with its driver ready, the way engines.Service
// hands one to the client. A mount without a driver cannot be opened.
func localMount(t *testing.T, id int64, name, root string) engine.Mount {
	t.Helper()
	driver, err := storage.CreateDriver("local", storage.Config{"root_path": root})
	if err != nil {
		t.Fatalf("local driver: %v", err)
	}
	return engine.Mount{ID: id, Name: name, DriverType: "local", Driver: driver,
		Config: storage.Config{"root_path": root}}
}

// localEngines serves the built-in engine over real temporary directories, so the
// test exercises the whole adapter path against actual files.
type localEngines struct{ mounts []engine.Mount }

func (e *localEngines) Client(ctx context.Context, id int64) (engine.Client, error) {
	return engine.New(ctx,
		engine.Engine{ID: id, Type: engine.EngineTypeTaosync, URL: engine.InternalURL, Protected: true},
		&mountProvider{mounts: e.mounts})
}

type mountProvider struct{ mounts []engine.Mount }

func (p *mountProvider) Mounts(ctx context.Context, engineID int64) ([]engine.Mount, error) {
	return p.mounts, nil
}

func openStore(t *testing.T) *repository.Store {
	t.Helper()
	store, err := repository.Open(filepath.Join(t.TempDir(), "taoSync.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	// The snapshot tables are created by the migration, exactly as cmd/opensync does
	// before serving; without it the snapshot reader has nothing to read.
	if _, err := repository.Migrate(store.DB(), "", "RANDOM", func(string) (string, error) { return "x", nil }); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return store
}

func loadConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.Load(config.Options{DataDir: filepath.Join(t.TempDir(), "data"), Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

// TestRunCopiesFilesThroughTheAdapter is the adapter's contract test: a job over
// local mounts really copies a file, and the delivered item is reported back.
func TestRunCopiesFilesThroughTheAdapter(t *testing.T) {
	sourceRoot := t.TempDir()
	targetRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(sourceRoot, "report.txt"), []byte("hello adapter"), 0o644); err != nil {
		t.Fatalf("seed source: %v", err)
	}
	engines := &localEngines{mounts: []engine.Mount{
		localMount(t, 1, "src", sourceRoot),
		localMount(t, 2, "dst", targetRoot),
	}}

	store := openStore(t)
	runner := NewRunner(Deps{Store: store, Engines: engines, Config: loadConfig(t)})

	openlistID := int64(1)
	if _, err := store.Exec("insert into job(id,srcPath,dstPath,openlistId,method,sourceMode) values(1,'/src','/dst',1,1,1)"); err != nil {
		t.Fatal(err)
	}
	var reported []jobs.Item
	result, err := runner.Run(context.Background(), jobs.Ticket{
		Job: repository.Job{
			ID:         1,
			SrcPath:    "/src",
			DstPath:    "/dst",
			OpenListID: &openlistID,
			Method:     1,
			SourceMode: 1,
		},
		TaskID:   7,
		Identity: jobs.SnapshotIdentity{SrcPath: "/src", DstPath: "/dst"},
		Now:      func() int64 { return time.Now().Unix() },
		Report: func(item jobs.Item) error {
			reported = append(reported, item)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	delivered, err := os.ReadFile(filepath.Join(targetRoot, "report.txt"))
	if err != nil {
		t.Fatalf("target file missing: %v", err)
	}
	if string(delivered) != "hello adapter" {
		t.Fatalf("target content = %q", delivered)
	}
	if len(result.Items) == 0 || len(reported) == 0 {
		t.Fatalf("no items reported: result=%d reported=%d", len(result.Items), len(reported))
	}
	// A run records directory bookkeeping beside the transfers, so look for the
	// record that describes the delivered file rather than assuming an order.
	var file *jobs.Item
	for index := range result.Items {
		if result.Items[index].FileName == "report.txt" {
			file = &result.Items[index]
			break
		}
	}
	if file == nil {
		t.Fatalf("no item for report.txt among %d items", len(result.Items))
	}
	if file.Status != repository.ItemStatusSuccess {
		t.Fatalf("file item status = %d, want success", file.Status)
	}
	if file.DstPath == "" {
		t.Fatal("the delivered file item has no destination path")
	}
	if !result.SourceScanComplete {
		t.Fatal("a complete local scan must be reported as complete")
	}
}
func TestRetryTransfersOnlyClaimedFile(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, name := range []string{"claimed", "unclaimed"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	db := openStore(t)
	runner := NewRunner(Deps{Store: db, Config: loadConfig(t), Engines: &localEngines{mounts: []engine.Mount{localMount(t, 1, "src", src), localMount(t, 2, "dst", dst)}}})
	engineID := int64(1)
	rows := []map[string]any{{"id": int64(22), "type": 0, "srcPath": "/src/", "dstPath": "/dst/", "fileName": "claimed", "fileSize": 7}}
	var completed int64
	var progress []int64
	result, err := runner.Run(context.Background(), jobs.Ticket{
		Job: repository.Job{ID: 1, OpenListID: &engineID, SrcPath: "/src", DstPath: "/dst", Method: 1}, TaskID: 5,
		Now: func() int64 { return 10 }, Report: func(jobs.Item) error { return nil },
		Progress: func(item jobs.Item) { progress = append(progress, item.Status) },
		NextRetry: func() map[string]any {
			if len(rows) == 0 {
				return nil
			}
			row := rows[0]
			rows = rows[1:]
			return row
		},
		FinishRetry: func(id, status int64, msg, reason *string) error {
			if status != 2 || msg != nil || reason != nil {
				t.Errorf("status=%d message=%v reason=%v", status, msg, reason)
			}
			completed = id
			return nil
		},
	})
	if err != nil || completed != 22 || result.Status != 2 {
		t.Fatalf("result=%+v completed=%d err=%v", result, completed, err)
	}
	content, err := os.ReadFile(filepath.Join(dst, "claimed"))
	if err != nil || string(content) != "claimed" {
		t.Fatalf("copied %q: %v", content, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "unclaimed")); !os.IsNotExist(err) {
		t.Fatal("unclaimed file touched")
	}
	if len(progress) < 2 || progress[0] != repository.ItemStatusWaiting || progress[1] != repository.ItemStatusRunning {
		t.Fatalf("progress %v", progress)
	}
}
