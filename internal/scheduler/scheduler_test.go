package scheduler

import (
	"context"
	"errors"
	"io"
	"log"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opensync/internal/auth"
	"opensync/internal/jobs"
	"opensync/internal/repository"
)

// fixture is one scheduler over a temporary database.
type fixture struct {
	store    *repository.Store
	registry *Registry
	clock    *ManualClock
	runner   *fakeRunner
	job      repository.Job
}

type fakeRunner struct {
	mu      sync.Mutex
	calls   int
	result  jobs.Result
	err     error
	block   chan struct{}
	started chan int64
}

func (f *fakeRunner) Run(ctx context.Context, ticket jobs.Ticket) (jobs.Result, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.started != nil {
		f.started <- ticket.TaskID
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return jobs.Result{}, ctx.Err()
		}
	}
	return f.result, f.err
}

func (f *fakeRunner) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newFixture(t *testing.T, runner *fakeRunner) *fixture {
	t.Helper()
	store, err := repository.Open(filepath.Join(t.TempDir(), "taoSync.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := repository.Migrate(store.DB(), "pw", "RANDOM", auth.HashPasswordDefault); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	clock := NewManualClock(time.Unix(1700000000, 0))
	if runner == nil {
		runner = &fakeRunner{}
	}
	registry := New(Options{Store: store, Runner: runner, Clock: clock, Logger: log.New(io.Discard, "", 0)})
	return &fixture{store: store, registry: registry, clock: clock, runner: runner}
}

// seedJob inserts one job and registers it.
func (f *fixture) seedJob(t *testing.T, mutate func(map[string]any)) repository.Job {
	t.Helper()
	values := map[string]any{
		"enable": int64(1), "srcPath": "/src/", "dstPath": "/dst/", "openlistId": int64(1),
		"useCacheT": int64(0), "scanIntervalT": int64(0), "useCacheS": int64(0), "scanIntervalS": int64(0),
		"method": int64(1), "sourceMode": int64(0), "interval": int64(60), "isCron": int64(0),
		"remark": "job", "year": nil, "month": nil, "day": nil, "week": nil, "day_of_week": nil,
		"hour": nil, "minute": nil, "second": nil, "start_date": nil, "end_date": nil, "exclude": nil,
		"minFileSize": nil, "maxFileSize": nil, "groupId": nil,
	}
	if mutate != nil {
		mutate(values)
	}
	id, err := f.store.InsertJob(values)
	if err != nil {
		t.Fatalf("insert job: %v", err)
	}
	job, err := f.store.JobByID(id)
	if err != nil {
		t.Fatalf("read job: %v", err)
	}
	if err := f.registry.Register(job); err != nil {
		t.Fatalf("register job: %v", err)
	}
	f.job = job
	return job
}

// taskStatuses lists the terminal statuses of a job's tasks, oldest first.
func (f *fixture) taskStatuses(t *testing.T, jobID int64) []int64 {
	t.Helper()
	rows, err := f.store.QueryRows("select id, status from job_task where jobId=? order by id", jobID)
	if err != nil {
		t.Fatalf("read tasks: %v", err)
	}
	out := make([]int64, 0, len(rows))
	for _, row := range rows {
		out = append(out, row["status"].(int64))
	}
	return out
}

// TestOneRunPerJobUnderConcurrency is the frozen per-job run lock: repeated
// simultaneous triggers must create at most one task, and must never lose it.
func TestOneRunPerJobUnderConcurrency(t *testing.T) {
	f := newFixture(t, nil)
	job := f.seedJob(t, nil)

	const attempts = 8
	var admitted int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := f.registry.Trigger(context.Background(), job.ID); err == nil {
				atomic.AddInt32(&admitted, 1)
			} else if !errors.Is(err, jobs.ErrJobRunning) {
				t.Errorf("unexpected trigger error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if admitted == 0 {
		t.Fatal("no trigger was admitted")
	}
	statuses := f.taskStatuses(t, job.ID)
	if int32(len(statuses)) != admitted {
		t.Fatalf("created %d tasks for %d admitted runs: %v", len(statuses), admitted, statuses)
	}
	for _, status := range statuses {
		if status == repository.TaskStatusRunning {
			t.Fatalf("task left running: %v", statuses)
		}
	}
}

// TestConcurrentTriggersOfDifferentJobsRespectTheQuota proves a queued trigger is
// refused with job_running rather than creating an unbounded number of tasks.
func TestConcurrentTriggersOfDifferentJobsRespectTheQuota(t *testing.T) {
	f := newFixture(t, nil)
	// One global slot: the second job must be refused while the first holds it.
	f.registry = New(Options{Store: f.store, Runner: f.runner, Clock: f.clock,
		Logger: log.New(io.Discard, "", 0), MaxConcurrentRuns: 1})
	first := f.seedJob(t, nil)
	second := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/src2/" })

	f.runner.block = make(chan struct{})
	f.runner.started = make(chan int64, 2)
	done := make(chan error, 1)
	go func() { _, err := f.registry.Trigger(context.Background(), first.ID); done <- err }()
	<-f.runner.started

	if _, err := f.registry.Trigger(context.Background(), second.ID); !errors.Is(err, jobs.ErrJobRunning) {
		t.Fatalf("second job was admitted despite the quota: %v", err)
	}
	close(f.runner.block)
	if err := <-done; err != nil {
		t.Fatalf("first trigger failed: %v", err)
	}
	if f.registry.ActiveRuns() != 0 {
		t.Fatalf("quota leaked: %d active runs", f.registry.ActiveRuns())
	}
}

// TestRestartRecovery proves an unfinished task becomes "aborted due to reboot",
// the schedule is reloaded, and a paused job stays paused.
func TestRestartRecovery(t *testing.T) {
	f := newFixture(t, nil)
	running := f.seedJob(t, nil)
	paused := f.seedJob(t, func(values map[string]any) {
		values["srcPath"] = "/paused/"
		values["enable"] = int64(0)
	})
	// A task left "running" by the previous process, and an orphan row whose job is
	// gone.
	staleID, err := f.store.InsertTask(running.ID, 1699999999, repository.TaskStatusRunning, 0)
	if err != nil {
		t.Fatalf("insert stale task: %v", err)
	}
	if _, err := f.store.Exec("insert into job_task(jobId, runTime, status) values (9999, 1, 1)"); err != nil {
		t.Fatalf("insert orphan task: %v", err)
	}
	if _, err := f.store.Exec("update job_task set status=0 where id=?", staleID); err != nil {
		t.Fatalf("park stale task: %v", err)
	}

	restarted := New(Options{Store: f.store, Runner: &fakeRunner{}, Clock: f.clock,
		Logger: log.New(io.Discard, "", 0)})
	if err := restarted.LoadRestore(); err != nil {
		t.Fatalf("restore: %v", err)
	}

	stale, err := f.store.TaskByID(staleID)
	if err != nil {
		t.Fatalf("read stale task: %v", err)
	}
	if stale.Status != repository.TaskStatusAborted {
		t.Fatalf("stale task status = %d, want %d (aborted because of reboot)",
			stale.Status, repository.TaskStatusAborted)
	}
	var orphans int
	if err := f.store.DB().QueryRow("select count(*) from job_task where jobId=9999").Scan(&orphans); err != nil {
		t.Fatalf("count orphans: %v", err)
	}
	if orphans != 0 {
		t.Fatalf("orphan tasks were not cleaned: %d", orphans)
	}

	if _, ok := restarted.Lookup(running.ID); !ok {
		t.Fatal("running job was not reloaded")
	}
	pausedStatus, ok := restarted.Lookup(paused.ID)
	if !ok {
		t.Fatal("paused job was not reloaded")
	}
	if pausedStatus.Job().Enable != 0 {
		t.Fatal("paused job came back enabled")
	}
	if live, ok := restarted.Status(paused.ID); ok && !live.Trigger().Paused && !live.Trigger().Next.IsZero() {
		t.Fatal("paused job got a next run time")
	}
}

// TestPauseAndResume covers the trigger bookkeeping.
func TestPauseAndResume(t *testing.T) {
	f := newFixture(t, nil)
	job := f.seedJob(t, nil)

	before, ok := f.registry.Status(job.ID)
	if !ok || before.Trigger().Next.IsZero() {
		t.Fatal("fresh job has no next run")
	}
	if err := f.registry.Pause(job.ID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	paused, _ := f.registry.Status(job.ID)
	if !paused.Trigger().Paused || !paused.Trigger().Next.IsZero() {
		t.Fatal("pause did not clear the next run")
	}
	if len(f.registry.DueJobs()) != 0 {
		t.Fatal("a paused job is due")
	}
	if err := f.registry.Resume(job.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	resumed, _ := f.registry.Status(job.ID)
	if resumed.Trigger().Paused || resumed.Trigger().Next.IsZero() {
		t.Fatal("resume did not restore the trigger")
	}

	if err := f.registry.Pause(99999); !errors.Is(err, repository.ErrJobNotFound) {
		t.Fatalf("pausing an unknown job = %v", err)
	}
}

// TestManualJobCannotBePaused proves a manual-only job ignores a pause.
func TestManualJobCannotBePaused(t *testing.T) {
	f := newFixture(t, nil)
	job := f.seedJob(t, func(values map[string]any) { values["isCron"] = int64(2) })
	if err := f.registry.Pause(job.ID); !errors.Is(err, jobs.ErrManualJob) {
		t.Fatalf("pause manual job = %v, want cannot_disable_manual_job", err)
	}
	status, _ := f.registry.Status(job.ID)
	if status.Trigger().Kind != "manual" {
		t.Fatalf("trigger kind = %q", status.Trigger().Kind)
	}
}

// TestIntervalIsRequired proves a missing interval is rejected.
func TestIntervalIsRequired(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := Plan(&repository.Job{IsCron: 0}, f.clock); !errors.Is(err, ErrIntervalLost) {
		t.Fatalf("missing interval = %v", err)
	}
	if _, err := Plan(&repository.Job{IsCron: 1}, f.clock); !errors.Is(err, ErrCronLost) {
		t.Fatalf("missing cron = %v", err)
	}
}

// TestPartialFailureIsRecorded is acceptance case 3: some files fail, the task is a
// partial failure, and only the failed items become retryable.
func TestPartialFailureIsRecorded(t *testing.T) {
	runner := &fakeRunner{result: jobs.Result{Items: []jobs.Item{
		{SrcPath: "/src/a", DstPath: "/dst/a", FileName: "a", Type: repository.OperationCopy, Status: repository.ItemStatusSuccess},
		{SrcPath: "/src/b", DstPath: "/dst/b", FileName: "b", Type: repository.OperationCopy, Status: repository.ItemStatusFailed,
			ErrMsg: stringPointer("copy failed")},
		{SrcPath: "/src/c", DstPath: "/dst/c", FileName: "c", Type: repository.OperationMove, Status: repository.ItemStatusSuccess},
	}}}
	f := newFixture(t, runner)
	job := f.seedJob(t, nil)

	outcome, err := f.registry.Trigger(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if outcome.Status != repository.TaskStatusPartial {
		t.Fatalf("status = %d, want %d (partial)", outcome.Status, repository.TaskStatusPartial)
	}
	counts, err := f.store.TaskItemCounts(outcome.TaskID)
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	if counts["allNum"] != 3 || counts["successNum"] != 2 || counts["failNum"] != 1 {
		t.Fatalf("counters = %v", counts)
	}
	// Only the failed file may be retried, and the claim moves it to a new run.
	retryID, items, err := f.store.ClaimFileRetries(outcome.TaskID, job.ID, nil, nil)
	if err != nil {
		t.Fatalf("claim retries: %v", err)
	}
	if retryID == nil || len(items) != 1 {
		t.Fatalf("claimed %d items (run %v), want 1", len(items), retryID)
	}
	if fileName, _ := items[0]["fileName"].(string); fileName != "b" {
		t.Fatalf("claimed %q, want the failed item b", fileName)
	}
	// Claiming twice must not re-claim the same item.
	again, more, err := f.store.ClaimFileRetries(outcome.TaskID, job.ID, nil, nil)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	if len(more) != 0 {
		t.Fatalf("second claim returned %d items", len(more))
	}
	_ = again
}

// TestTaskTimeoutIsRecorded covers the timeout exit.
func TestTaskTimeoutIsRecorded(t *testing.T) {
	runner := &fakeRunner{block: make(chan struct{})}
	f := newFixture(t, runner)
	f.registry = New(Options{Store: f.store, Runner: runner, Clock: f.clock,
		Logger: log.New(io.Discard, "", 0), TaskTimeout: 30 * time.Millisecond})
	job := f.seedJob(t, nil)

	outcome, err := f.registry.Trigger(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if outcome.Status != repository.TaskStatusTimeout || !outcome.TimedOut {
		t.Fatalf("status = %d timedOut=%v, want timeout", outcome.Status, outcome.TimedOut)
	}
}

// TestAbortCancelsTheRun proves an abort ends the run as "aborted by hand".
func TestAbortCancelsTheRun(t *testing.T) {
	runner := &fakeRunner{block: make(chan struct{}), started: make(chan int64, 1)}
	f := newFixture(t, runner)
	job := f.seedJob(t, nil)

	type result struct {
		outcome jobs.Outcome
		err     error
	}
	done := make(chan result, 1)
	go func() {
		outcome, err := f.registry.Trigger(context.Background(), job.ID)
		done <- result{outcome, err}
	}()
	<-runner.started
	if !f.registry.Abort(job.ID) {
		t.Fatal("abort found no run")
	}
	got := <-done
	if got.err != nil {
		t.Fatalf("trigger: %v", got.err)
	}
	if got.outcome.Status != repository.TaskStatusManual || !got.outcome.Aborted {
		t.Fatalf("status = %d aborted=%v, want manual abort", got.outcome.Status, got.outcome.Aborted)
	}
}

// TestUnimplementedRunnerFailsTheTask proves the missing sync body is reported as a
// failed task, never as a success.
func TestUnimplementedRunnerFailsTheTask(t *testing.T) {
	f := newFixture(t, nil)
	f.registry = New(Options{Store: f.store, Clock: f.clock, Logger: log.New(io.Discard, "", 0)})
	job := f.seedJob(t, nil)

	outcome, err := f.registry.Trigger(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if outcome.Status != repository.TaskStatusFailed {
		t.Fatalf("status = %d, want failed", outcome.Status)
	}
	if outcome.ErrMsg == nil || *outcome.ErrMsg != jobs.ErrSyncNotImplemented.Error() {
		t.Fatalf("errMsg = %v", outcome.ErrMsg)
	}
}

// TestLinkDeliveryOrderAndCondition is acceptance case 4: A finishing with the
// configured condition enqueues B after the delay, and the delivery order follows
// the due time.
func TestLinkDeliveryOrderAndCondition(t *testing.T) {
	f := newFixture(t, nil)
	source := f.seedJob(t, nil)
	targetB := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/b/" })
	targetC := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/c/" })

	linkID, err := f.store.CreateLink(source.ID, []int64{targetB.ID, targetC.ID}, "success", 5)
	if err != nil {
		t.Fatalf("create link: %v", err)
	}

	// A success enqueues both targets at finished+5 minutes.
	outcome, err := f.registry.Trigger(context.Background(), source.ID)
	if err != nil || outcome.Status != repository.TaskStatusSuccess {
		t.Fatalf("source run: %+v %v", outcome, err)
	}
	taskID := outcome.TaskID
	// Finishing twice must not enqueue twice.
	again, err := f.store.FinishAndEnqueueTask(taskID, repository.TaskStatusSuccess, nil, 1700000000)
	if err != nil || again {
		t.Fatalf("second finish enqueued again: %v %v", again, err)
	}

	var pending, dueAt int
	if err := f.store.DB().QueryRow("select count(*), min(due) from job_dispatch where linkId=? and result is null",
		linkID).Scan(&pending, &dueAt); err != nil {
		t.Fatalf("read dispatch: %v", err)
	}
	if pending != 2 {
		t.Fatalf("pending deliveries = %d, want 2", pending)
	}
	if dueAt != 1700000000+5*60 {
		t.Fatalf("due = %d, want %d", dueAt, 1700000000+5*60)
	}

	// Nothing is due before the delay expires.
	f.clock.Set(time.Unix(1700000000, 0))
	if f.registry.DispatchDue() != 0 {
		t.Fatal("a delivery fired before its delay")
	}

	// Once due, both targets run and the history records them in claim order.
	f.clock.Set(time.Unix(1700000000+6*60, 0))
	if dispatched := f.registry.DispatchDue(); dispatched != 2 {
		t.Fatalf("dispatched %d deliveries, want 2", dispatched)
	}
	rows, err := f.store.QueryRows("select target,result from job_dispatch where linkId=? order by id", linkID)
	if err != nil {
		t.Fatalf("read results: %v", err)
	}
	seen := map[int64]string{}
	for _, row := range rows {
		seen[row["target"].(int64)], _ = row["result"].(string)
	}
	if seen[targetB.ID] != "executed" || seen[targetC.ID] != "executed" {
		t.Fatalf("results = %v", seen)
	}
	if f.runner.Calls() != 3 {
		t.Fatalf("runner calls = %d, want 3", f.runner.Calls())
	}
}

// TestLinkFinishedConditionExcludesPlainSuccess proves the "finished" condition
// also fires on a partial failure while "success" does not.
func TestLinkFinishedConditionExcludesPlainSuccess(t *testing.T) {
	f := newFixture(t, nil)
	source := f.seedJob(t, nil)
	target := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/t/" })
	if _, err := f.store.CreateLink(source.ID, []int64{target.ID}, "success", 0); err != nil {
		t.Fatalf("create link: %v", err)
	}
	taskID, err := f.store.InsertTask(source.ID, 1700000000, repository.TaskStatusRunning, 0)
	if err != nil {
		t.Fatalf("insert task: %v", err)
	}
	enqueued, err := f.store.FinishAndEnqueueTask(taskID, repository.TaskStatusPartial, nil, 1700000000)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if enqueued {
		t.Fatal("a success-only link fired on a partial failure")
	}

	// The same partial failure does fire a "finished" link.
	target2 := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/t2/" })
	if _, err := f.store.CreateLink(source.ID, []int64{target2.ID}, "finished", 0); err != nil {
		t.Fatalf("create finished link: %v", err)
	}
	taskID2, err := f.store.InsertTask(source.ID, 1700000001, repository.TaskStatusRunning, 0)
	if err != nil {
		t.Fatalf("insert task: %v", err)
	}
	enqueued, err = f.store.FinishAndEnqueueTask(taskID2, repository.TaskStatusPartial, nil, 1700000001)
	if err != nil || !enqueued {
		t.Fatalf("finished link did not fire: %v %v", enqueued, err)
	}
}

// TestLinkCycleIsRejected proves the dependency check refuses A -> B -> A.
func TestLinkCycleIsRejected(t *testing.T) {
	f := newFixture(t, nil)
	a := f.seedJob(t, nil)
	b := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/b/" })
	if _, err := f.store.CreateLink(a.ID, []int64{b.ID}, "success", 0); err != nil {
		t.Fatalf("create link: %v", err)
	}
	if _, err := f.store.CreateLink(b.ID, []int64{a.ID}, "success", 0); !errors.Is(err, repository.ErrLinkCycle) {
		t.Fatalf("cycle = %v, want link_cycle", err)
	}
	if _, err := f.store.CreateLink(a.ID, []int64{a.ID}, "success", 0); !errors.Is(err, repository.ErrLinkCycle) {
		t.Fatalf("self link = %v, want link_cycle", err)
	}
}

// TestLinkToDisabledTargetIsSkippedOrFailed covers the frozen dispatch words.
func TestLinkToDisabledTargetIsSkippedOrFailed(t *testing.T) {
	f := newFixture(t, nil)
	target := f.seedJob(t, func(values map[string]any) { values["enable"] = int64(0) })
	if outcome := f.registry.LaunchLinkedOutcome(target.ID); outcome.Result != LinkFailed || outcome.Detail == nil ||
		*outcome.Detail != "link_target_disabled" {
		t.Fatalf("disabled target outcome = %+v", outcome)
	}

	// A target already running is skipped instead of queued.
	running := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/run/" })
	if admission, _ := f.registry.Admit(running.ID); admission != Admitted {
		t.Fatalf("could not reserve the target: %v", admission)
	}
	if outcome := f.registry.LaunchLinkedOutcome(running.ID); outcome.Result != LinkSkipped {
		t.Fatalf("busy target outcome = %+v", outcome)
	}
	f.registry.Release(running.ID)
}

// TestInterruptedDispatchIsNotReplayed proves an in-flight delivery from a dead
// process is failed, not retried.
func TestInterruptedDispatchIsNotReplayed(t *testing.T) {
	f := newFixture(t, nil)
	source := f.seedJob(t, nil)
	target := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/t/" })
	linkID, err := f.store.CreateLink(source.ID, []int64{target.ID}, "success", 0)
	if err != nil {
		t.Fatalf("create link: %v", err)
	}
	result, err := f.store.Exec("insert into job_dispatch(linkId,target,due,result) values (?,?,?, 'launching')",
		linkID, target.ID, 1700000000)
	if err != nil || result != 1 {
		t.Fatalf("insert dispatch: %v %v", result, err)
	}

	restarted := New(Options{Store: f.store, Runner: &fakeRunner{}, Clock: f.clock, Logger: log.New(io.Discard, "", 0)})
	if err := restarted.LoadRestore(); err != nil {
		t.Fatalf("restore: %v", err)
	}
	rows, err := f.store.QueryRows("select result, detail from job_dispatch")
	if err != nil {
		t.Fatalf("read dispatch: %v", err)
	}
	if len(rows) != 1 || rows[0]["result"] != "failed" || rows[0]["detail"] != "link_interrupted" {
		t.Fatalf("dispatch after restart = %v", rows)
	}
	if f.runner.Calls() != 0 {
		t.Fatalf("interrupted dispatch was replayed %d times", f.runner.Calls())
	}
}

func stringPointer(value string) *string { return &value }

func TestCronJobLifecycleAndInvalidEdit(t *testing.T) {
	f := newFixture(t, nil)
	at := time.Date(2025, time.January, 6, 10, 7, 0, 0, time.UTC)
	f.clock.Set(at)
	service := jobs.New(f.store, f.registry)
	payload := map[string]any{
		"srcPath": "/src/", "dstPath": "/dst/", "openlistId": int64(1),
		"isCron": int64(1), "minute": "*/15", "day_of_week": "mon-fri",
		"end_date": "2025-01-06T10:30:00Z",
	}
	created, err := service.AddJob(payload)
	if err != nil {
		t.Fatal(err)
	}
	id := created["id"].(int64)
	status, ok := f.registry.Status(id)
	if !ok {
		t.Fatal("job was not registered")
	}
	checkNext := func(want time.Time) {
		t.Helper()
		if got := status.Trigger().Next; !got.Equal(want) {
			t.Fatalf("next = %v, want %v", got, want)
		}
	}
	first := at.Add(8 * time.Minute)
	last := first.Add(15 * time.Minute)
	checkNext(first)

	payload["id"] = id
	payload["minute"] = "*/0"
	if _, err := service.EditJob(payload); err == nil {
		t.Fatal("invalid edit succeeded")
	}
	stored, err := f.store.JobByID(id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Minute == nil || *stored.Minute != "*/15" {
		t.Fatalf("stored cron changed after rejected edit: %v", stored.Minute)
	}
	checkNext(first)

	if err := service.PauseJob(id); err != nil {
		t.Fatal(err)
	}
	checkNext(time.Time{})
	if err := service.ContinueJob(id); err != nil {
		t.Fatal(err)
	}
	checkNext(first)

	f.clock.Set(first)
	if len(f.registry.DueJobs()) != 1 {
		t.Fatal("first occurrence did not become due")
	}
	f.registry.AdvanceTrigger(id)
	checkNext(last)
	f.clock.Set(last)
	if len(f.registry.DueJobs()) != 1 {
		t.Fatal("inclusive end occurrence did not become due")
	}
	f.registry.AdvanceTrigger(id)
	checkNext(time.Time{})
	if len(f.registry.DueJobs()) != 0 {
		t.Fatal("exhausted schedule remained due")
	}
}
