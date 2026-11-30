package syncing

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"taosync/internal/config"
	"taosync/internal/engine"
	"taosync/internal/jobs"
	"taosync/internal/repository"
	"taosync/internal/storage"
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
	// The snapshot tables are created by the migration, exactly as cmd/taosync does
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

	alistID := int64(1)
	var reported []jobs.Item
	result, err := runner.Run(context.Background(), jobs.Ticket{
		Job: repository.Job{
			ID:         1,
			SrcPath:    "/src",
			DstPath:    "/dst",
			AlistID:    &alistID,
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
