package sync

import (
	"context"
	"path/filepath"
	"testing"

	"taosync/internal/repository"
)

// TestSQLStoreRoundTrip exercises the production persistence path on a real SQLite
// file: item records, the task status, the committed source view and the retry
// outcome all land where the frozen schema expects them.
func TestSQLStoreRoundTrip(t *testing.T) {
	store, err := repository.Open(filepath.Join(t.TempDir(), "taoSync.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := repository.Migrate(store.DB(), "", "", func(value string) (string, error) {
		return "hashed:" + value, nil
	}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	sql := NewSQLStore(store)
	ctx := context.Background()
	jobID, err := store.Insert("insert into job(enable, srcPath, dstPath, alistId, method) values(1, '/src', '/dst', 1, 1)")
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	taskID, err := store.Insert("insert into job_task(jobId, status, runTime) values(?, 1, 0)", jobID)
	if err != nil {
		t.Fatalf("task: %v", err)
	}
	size := int64(12)
	items := []Item{
		{TaskID: taskID, SrcPath: text("/src"), DstPath: text("/dst"), FileName: text("a.txt"),
			FileSize: number(size), Type: TypeCopy, Status: StatusSuccess, CreateTime: 100},
		{TaskID: taskID, SrcPath: text("/src"), DstPath: text("/dst"), FileName: text("b.txt"),
			FileSize: number(size), Type: TypeCopy, Status: StatusFailed, CreateTime: 101,
			Reason: Errorf(CodeSourceEmptyProtect, "/src", "/dst")},
	}
	if err := sql.AddTaskItems(ctx, items); err != nil {
		t.Fatalf("items: %v", err)
	}
	rows, err := store.QueryRows("select fileName, status, retryReason from job_task_item order by id")
	if err != nil || len(rows) != 2 {
		t.Fatalf("items = %v (%v)", rows, err)
	}
	if stringValue(rows[1]["retryReason"]) == "" {
		t.Fatal("a typed failure must be stored as JSON, not as a rendered message")
	}
	if err := sql.UpdateTaskStatus(ctx, taskID, TaskPartial, nil, Counts{Success: 1, Fail: 1}); err != nil {
		t.Fatalf("status: %v", err)
	}
	status, err := store.Scalar("select status from job_task where id=?", taskID)
	if err != nil || intValue(status) != TaskPartial {
		t.Fatalf("status = %v (%v)", status, err)
	}
	entries := []Entry{{Path: "a.txt", Size: number(size)}, {Path: "docs", IsDir: true}}
	if err := sql.ReplaceSourceSnapshot(ctx, jobID, entries, "identity", true); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	snapshot, err := sql.SourceSnapshot(ctx, jobID)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if !snapshot.Initialized || len(snapshot.Entries) != 2 || snapshot.FullScanTime == 0 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if err := sql.CheckpointSourceFile(ctx, jobID, Entry{Path: "b.txt", Size: number(size)}, "identity", nil); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	snapshot, _ = sql.SourceSnapshot(ctx, jobID)
	if len(snapshot.Entries) != 3 {
		t.Fatalf("checkpoint must add one entry, got %d", len(snapshot.Entries))
	}
	itemID, err := store.Scalar("select min(id) from job_task_item where status=?", StatusFailed)
	if err != nil {
		t.Fatalf("item id: %v", err)
	}
	if err := sql.SaveRetryResult(ctx, taskID, intValue(itemID), StatusSuccess, nil); err != nil {
		t.Fatalf("retry result: %v", err)
	}
	retried, err := store.Scalar("select lastRetryStatus from job_task_item where id=?", intValue(itemID))
	if err != nil || intValue(retried) != StatusSuccess {
		t.Fatalf("retry status = %v (%v)", retried, err)
	}
}

// TestSQLCacheStore covers the listing cache on the real table, including the mount
// lifetime and the cloud folder ids an alias needs.
func TestSQLCacheStore(t *testing.T) {
	store, err := repository.Open(filepath.Join(t.TempDir(), "taoSync.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := repository.Migrate(store.DB(), "", "", func(value string) (string, error) {
		return "hashed:" + value, nil
	}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	mountID, err := store.Insert("insert into storage_mount(engineId, name, driverType, config) values(1, 'photos', 'aliyun', '{}')")
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	cache := NewSQLStore(store)
	size := int64(5)
	row := CacheRow{MountID: mountID, Path: "/photos", Strict: true, SourceReady: true,
		Entries: []CacheEntry{{Name: "a.jpg", Size: &size}}, Cloud: "aliyun", FolderID: "f-1"}
	if err := cache.Save(row); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, ok, err := cache.Load(mountID, "/photos")
	if err != nil || !ok || len(loaded.Entries) != 1 || loaded.Entries[0].Name != "a.jpg" {
		t.Fatalf("load = %+v (%v)", loaded, err)
	}
	days, epoch, ok, err := cache.MountCache(mountID)
	if err != nil || !ok || days != 30 || epoch != 1 {
		t.Fatalf("mount cache = %v %v %v (%v)", days, epoch, ok, err)
	}
	if path, ok, err := cache.ByFolder(mountID, "f-1"); err != nil || !ok || path != "/photos" {
		t.Fatalf("by folder = %q %v (%v)", path, ok, err)
	}
	if owner, path, ok, err := cache.ByCloudFolder("aliyun", "f-1"); err != nil || !ok || owner != mountID || path != "/photos" {
		t.Fatalf("by cloud folder = %d %q %v (%v)", owner, path, ok, err)
	}
	if err := cache.Save(CacheRow{MountID: mountID, Path: "/photos/2024", Entries: nil}); err != nil {
		t.Fatalf("save child: %v", err)
	}
	if err := cache.Forget(mountID, "/photos"); err != nil {
		t.Fatalf("forget: %v", err)
	}
	if _, ok, _ := cache.Load(mountID, "/photos/2024"); ok {
		t.Fatal("forget must drop the subtree")
	}
}
