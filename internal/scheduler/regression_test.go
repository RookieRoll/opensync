package scheduler

import (
	"context"
	"io"
	"log"
	"path/filepath"
	"testing"

	"opensync/internal/auth"
	"opensync/internal/jobs"
	"opensync/internal/repository"
)

// TestReportedItemsAreNotDuplicated is the regression for the double write: the
// runner reports each delivered file through Ticket.Report and then returns the same
// items in Result, so the final commit must replace them instead of inserting them
// again.
func TestReportedItemsAreNotDuplicated(t *testing.T) {
	items := []jobs.Item{
		{SrcPath: "/src/a", DstPath: "/dst/a", FileName: "a", Type: repository.OperationCopy,
			Status: repository.ItemStatusSuccess},
		{SrcPath: "/src/b", DstPath: "/dst/b", FileName: "b", Type: repository.OperationCopy,
			Status: repository.ItemStatusSuccess},
		{SrcPath: "/src/c", DstPath: "/dst/c", FileName: "c", Type: repository.OperationMove,
			Status: repository.ItemStatusFailed},
	}
	// reportingRunner persists every item through Report, exactly like a real run, and
	// returns the same set as its result.
	runner := &reportingRunner{items: items}
	f := newFixture(t, nil)
	f.registry = New(Options{Store: f.store, Runner: runner, Clock: f.clock,
		Logger: log.New(io.Discard, "", 0)})
	job := f.seedJob(t, nil)

	outcome, err := f.registry.Trigger(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if outcome.Status != repository.TaskStatusPartial {
		t.Fatalf("status = %d, want partial", outcome.Status)
	}

	var rows int
	if err := f.store.DB().QueryRow("select count(*) from job_task_item where taskId=?",
		outcome.TaskID).Scan(&rows); err != nil {
		t.Fatalf("count items: %v", err)
	}
	if rows != len(items) {
		t.Fatalf("job_task_item rows = %d, want %d (reported items must not be duplicated)",
			rows, len(items))
	}

	// The durable rows must carry the final statuses, not the intermediate ones.
	byName := map[string]int64{}
	list, err := f.store.QueryRows("select fileName, status from job_task_item where taskId=?", outcome.TaskID)
	if err != nil {
		t.Fatalf("read items: %v", err)
	}
	for _, row := range list {
		name, _ := row["fileName"].(string)
		byName[name] = row["status"].(int64)
	}
	if byName["a"] != repository.ItemStatusSuccess || byName["b"] != repository.ItemStatusSuccess ||
		byName["c"] != repository.ItemStatusFailed {
		t.Fatalf("stored statuses = %v", byName)
	}

	counts, err := f.store.TaskItemCounts(outcome.TaskID)
	if err != nil {
		t.Fatalf("counters: %v", err)
	}
	if counts["allNum"] != int64(len(items)) {
		t.Fatalf("allNum = %d, want %d", counts["allNum"], len(items))
	}
}

// silentRunner returns items without reporting them, so only the final commit writes
// them. Report is optional; a runner that reports nothing must still have its items
// persisted by the commit.
type silentRunner struct{}

func (r *silentRunner) Run(ctx context.Context, ticket jobs.Ticket) (jobs.Result, error) {
	return jobs.Result{Items: []jobs.Item{{
		SrcPath: "/src/a", DstPath: "/dst/a", FileName: "a",
		Type: repository.OperationCopy, Status: repository.ItemStatusSuccess,
	}}}, nil
}

// reportingRunner reports every item through Report and returns the same list.
type reportingRunner struct{ items []jobs.Item }

func (r *reportingRunner) Run(ctx context.Context, ticket jobs.Ticket) (jobs.Result, error) {
	for _, item := range r.items {
		if err := ticket.Report(item); err != nil {
			return jobs.Result{Items: r.items}, err
		}
	}
	return jobs.Result{Items: r.items}, nil
}

// TestCommitFailureIsNotReportedAsSuccess is the regression for log-and-succeed: when
// the terminal state cannot be persisted, the caller must not see a success.
func TestCommitFailureIsNotReportedAsSuccess(t *testing.T) {
	f := newFixture(t, nil)
	// The runner returns items without reporting them, which is allowed: the final
	// commit is responsible for persisting them. Those items are what makes the commit
	// write to the table we are about to hide.
	f.registry = New(Options{Store: f.store, Runner: &silentRunner{}, Clock: f.clock,
		Logger: log.New(io.Discard, "", 0)})
	job := f.seedJob(t, nil)

	// Make the task-item write fail by renaming the table the commit writes to. The
	// fake runner never calls Report, so the first write attempted is the commit.
	if _, err := f.store.Exec("alter table job_task_item rename to job_task_item_gone"); err != nil {
		t.Fatalf("prepare failing store: %v", err)
	}

	outcome, err := f.registry.Trigger(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if outcome.Status == repository.TaskStatusSuccess {
		t.Fatalf("a run whose commit failed was reported as success: %+v", outcome)
	}
	if outcome.Status != repository.TaskStatusFailed {
		t.Fatalf("status = %d, want failed", outcome.Status)
	}
	if outcome.CommitErr == nil {
		t.Fatal("commit failure was not surfaced to the caller")
	}
	if outcome.ErrMsg == nil || *outcome.ErrMsg == "" {
		t.Fatal("commit failure has no visible message")
	}

	// The task row must not claim success either; it is left running so the next start
	// repairs it (status 4).
	var status int64
	if err := f.store.DB().QueryRow("select status from job_task where id=?", outcome.TaskID).Scan(&status); err != nil {
		t.Fatalf("read task: %v", err)
	}
	if status == repository.TaskStatusSuccess || status == repository.TaskStatusPartial {
		t.Fatalf("stored status = %d, must not be a success state", status)
	}
}

// TestSourceSnapshotInvalidatedOnPathChange is the regression for sameValue: two
// different non-numeric paths must compare as different, so an edited source path
// clears the source snapshot.
func TestSourceSnapshotInvalidatedOnPathChange(t *testing.T) {
	store, err := repository.Open(filepath.Join(t.TempDir(), "taoSync.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := repository.Migrate(store.DB(), "pw", "RANDOM", auth.HashPasswordDefault); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	registry := New(Options{Store: store, Runner: &fakeRunner{}, Clock: RealClock{},
		Logger: log.New(io.Discard, "", 0)})
	svc := jobs.New(store, registry)

	created, err := svc.AddJob(map[string]any{
		"srcPath": "/a/", "dstPath": "/dst/", "openlistId": int64(1), "method": int64(1),
		"interval": int64(30), "isCron": int64(0), "enable": int64(1), "sourceMode": int64(0),
	})
	if err != nil {
		t.Fatalf("add job: %v", err)
	}
	jobID := created["id"].(int64)

	// A recorded source snapshot represents "this source was scanned".
	if err := seedSnapshot(store, jobID); err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
	if count := snapshotCount(t, store, jobID); count != 1 {
		t.Fatalf("snapshot rows = %d, want 1", count)
	}

	// Editing the source path must clear it: /a/ and /b/ are different sources.
	if _, err := svc.EditJob(map[string]any{
		"id": jobID, "srcPath": "/b/", "dstPath": "/dst/", "openlistId": int64(1),
		"method": int64(1), "interval": int64(30), "isCron": int64(0), "enable": int64(1),
		"sourceMode": int64(0),
	}); err != nil {
		t.Fatalf("edit job: %v", err)
	}
	if count := snapshotCount(t, store, jobID); count != 0 {
		t.Fatalf("snapshot rows after a source change = %d, want 0 (must be invalidated)", count)
	}

	// An edit that leaves the source alone must keep the snapshot.
	if err := seedSnapshot(store, jobID); err != nil {
		t.Fatalf("re-seed snapshot: %v", err)
	}
	if _, err := svc.EditJob(map[string]any{
		"id": jobID, "srcPath": "/b/", "dstPath": "/dst/", "openlistId": int64(1),
		"method": int64(1), "interval": int64(45), "isCron": int64(0), "enable": int64(1),
		"remark": "only the interval changed", "sourceMode": int64(0),
	}); err != nil {
		t.Fatalf("edit job: %v", err)
	}
	if count := snapshotCount(t, store, jobID); count != 1 {
		t.Fatalf("snapshot rows after an unrelated edit = %d, want 1 (kept)", count)
	}
}

func seedSnapshot(store *repository.Store, jobID int64) error {
	if _, err := store.Exec("insert into job_source_snapshot(jobId, path, isDir, size) values (?, '/b/file', 0, 1)",
		jobID); err != nil {
		return err
	}
	_, err := store.Exec("insert into job_source_snapshot_meta(jobId, initialized, entryCount) values (?, 1, 1)",
		jobID)
	return err
}

func snapshotCount(t *testing.T, store *repository.Store, jobID int64) int {
	t.Helper()
	var count int
	if err := store.DB().QueryRow("select count(*) from job_source_snapshot where jobId=?", jobID).Scan(&count); err != nil {
		t.Fatalf("count snapshot: %v", err)
	}
	return count
}

// sameValue is unexported, so the numeric/text rules are pinned here as well.
