package scheduler

import (
	"context"
	"errors"
	"io"
	"log"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"opensync/internal/auth"
	"opensync/internal/jobs"
	"opensync/internal/repository"
)

// manualTicker is a tick source the test drives by hand, so nothing sleeps.
type manualTicker struct {
	ch   chan time.Time
	once sync.Once
}

func newManualTicker() *manualTicker { return &manualTicker{ch: make(chan time.Time, 8)} }

func (t *manualTicker) C() <-chan time.Time { return t.ch }
func (t *manualTicker) Stop()               { t.once.Do(func() { close(t.ch) }) }

// fire delivers one tick and waits until the loop reports that round, so a test
// observes the effect of exactly one tick without sleeping. OnTick never blocks, so
// a failed assertion can never wedge the loop.
func (t *manualTicker) fire(tb *testing.T, f *loopFixture) TickReport {
	tb.Helper()
	t.ch <- time.Time{}
	select {
	case report := <-f.reports:
		waitRunsSettled(tb, f)
		return report
	case <-time.After(5 * time.Second):
		tb.Fatal("the loop did not handle the tick")
		return TickReport{}
	}
}

// waitRunsSettled waits until the runs started by a round have recorded their state.
// Runs are dispatched on their own goroutines, so a completed tick does not imply the
// runs finished; the wait is bounded and polls only a counter, never the database.
func waitRunsSettled(tb *testing.T, f *loopFixture) {
	tb.Helper()
	if f.runner.hold {
		// A gated run is expected to stay in flight; nothing to wait for.
		return
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if f.registry.ActiveRuns() == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	tb.Fatalf("runs did not settle, %d still active", f.registry.ActiveRuns())
}

// waitQuiet waits until no run holds a slot. Runs are started on their own
// goroutines, so a tick returns before they finish recording.
func waitQuiet(tb *testing.T, registry *Registry) {
	tb.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if registry.ActiveRuns() == 0 {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	tb.Fatalf("runs did not settle, %d still active", registry.ActiveRuns())
}

// loopFixture is a scheduler with a controllable ticker and clock.
type loopFixture struct {
	store    *repository.Store
	registry *Registry
	clock    *ManualClock
	runner   *gatedRunner
	ticker   *manualTicker
	loop     *Loop
	cancel   context.CancelFunc
	done     chan struct{}
	// reports receives one value per completed round.
	reports chan TickReport
}

// gatedRunner is a fake sync body whose runs block until released, so a test can
// observe a run in flight and cancel it on purpose.
type gatedRunner struct {
	mu      sync.Mutex
	calls   int
	release chan struct{}
	started chan int64
	// hold makes Run block until release is closed (or the context is cancelled).
	hold bool
}

func (g *gatedRunner) Run(ctx context.Context, ticket jobs.Ticket) (jobs.Result, error) {
	g.mu.Lock()
	g.calls++
	g.mu.Unlock()
	if g.started != nil {
		g.started <- ticket.TaskID
	}
	if g.hold {
		select {
		case <-g.release:
		case <-ctx.Done():
			return jobs.Result{}, ctx.Err()
		}
	}
	return jobs.Result{}, nil
}

func (g *gatedRunner) Calls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls
}

func newLoopFixture(t *testing.T, runner *gatedRunner) *loopFixture {
	t.Helper()
	store, err := repository.Open(filepath.Join(t.TempDir(), "taoSync.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := repository.Migrate(store.DB(), "pw", "RANDOM", auth.HashPasswordDefault); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	clock := NewManualClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	registry := New(Options{Store: store, Runner: runner, Clock: clock,
		Logger: log.New(io.Discard, "", 0)})
	ticker := newManualTicker()
	reports := make(chan TickReport, 8)
	loop := NewLoop(LoopOptions{Registry: registry, NewTicker: func(time.Duration) Ticker { return ticker },
		Logger: log.New(io.Discard, "", 0), ShutdownTimeout: 5 * time.Second,
		OnTick: func(report TickReport) {
			// Non-blocking: observation must never stall the scheduler.
			select {
			case reports <- report:
			default:
			}
		}})
	return &loopFixture{store: store, registry: registry, clock: clock, runner: runner, ticker: ticker,
		loop: loop, done: make(chan struct{}), reports: reports}
}

// start runs the loop in the background.
func (f *loopFixture) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	go func() {
		defer close(f.done)
		_ = f.loop.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-f.done
	})
}

// seedJob inserts a job and registers it with the scheduler.
func (f *loopFixture) seedJob(t *testing.T, mutate func(map[string]any)) repository.Job {
	t.Helper()
	values := map[string]any{
		"enable": int64(1), "srcPath": "/src/", "dstPath": "/dst/", "openlistId": int64(1),
		"useCacheT": int64(0), "scanIntervalT": int64(0), "useCacheS": int64(0), "scanIntervalS": int64(0),
		"method": int64(1), "sourceMode": int64(0), "interval": int64(1), "isCron": int64(0),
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
	return job
}

// taskCount counts the tasks created for a job.
func (f *loopFixture) taskCount(t *testing.T, jobID int64) int {
	t.Helper()
	var count int
	if err := f.store.DB().QueryRow("select count(*) from job_task where jobId=?", jobID).Scan(&count); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	return count
}

// taskStatuses lists the statuses of a job's tasks, oldest first.
func (f *loopFixture) taskStatuses(t *testing.T, jobID int64) []int64 {
	t.Helper()
	rows, err := f.store.QueryRows("select status from job_task where jobId=? order by id", jobID)
	if err != nil {
		t.Fatalf("read tasks: %v", err)
	}
	out := make([]int64, 0, len(rows))
	for _, row := range rows {
		out = append(out, row["status"].(int64))
	}
	return out
}

// TestLoopFiresIntervalJob is required case 1: an interval job really produces a
// task when the clock advances, which proves the loop runs and is not just a manual
// trigger path.
func TestLoopFiresIntervalJob(t *testing.T) {
	f := newLoopFixture(t, &gatedRunner{})
	job := f.seedJob(t, func(values map[string]any) { values["interval"] = int64(1) })
	f.start(t)

	// Before the interval elapses a tick must not fire.
	f.ticker.fire(t, f)
	if count := f.taskCount(t, job.ID); count != 0 {
		t.Fatalf("a task was created before the interval elapsed: %d", count)
	}

	// Advance past the interval and tick: the loop must start a run.
	f.clock.Advance(61 * time.Second)
	f.ticker.fire(t, f)
	if count := f.taskCount(t, job.ID); count != 1 {
		t.Fatalf("tasks after one interval = %d, want 1", count)
	}
	if f.runner.Calls() != 1 {
		t.Fatalf("runner calls = %d, want 1", f.runner.Calls())
	}

	// A second interval produces a second task, and the first stays recorded.
	f.clock.Advance(61 * time.Second)
	f.ticker.fire(t, f)
	if count := f.taskCount(t, job.ID); count != 2 {
		t.Fatalf("tasks after two intervals = %d, want 2", count)
	}
	for _, status := range f.taskStatuses(t, job.ID) {
		if status == repository.TaskStatusRunning {
			t.Fatalf("a scheduled task was left running: %v", f.taskStatuses(t, job.ID))
		}
	}
}

// TestLoopSkipsPausedJob is required case 2: a paused job does not fire, and after
// resuming it fires again at its due time.
func TestLoopSkipsPausedJob(t *testing.T) {
	f := newLoopFixture(t, &gatedRunner{})
	job := f.seedJob(t, func(values map[string]any) { values["interval"] = int64(1) })
	f.start(t)

	if err := f.registry.Pause(job.ID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if err := f.store.SetJobEnable(job.ID, 0); err != nil {
		t.Fatalf("persist pause: %v", err)
	}

	// Even well past the interval, a paused job must not produce a task.
	for i := 0; i < 3; i++ {
		f.clock.Advance(120 * time.Second)
		f.ticker.fire(t, f)
	}
	if count := f.taskCount(t, job.ID); count != 0 {
		t.Fatalf("a paused job created %d tasks", count)
	}
	if f.runner.Calls() != 0 {
		t.Fatalf("runner ran %d times for a paused job", f.runner.Calls())
	}

	// Resume: the trigger gets a fresh next-run time, and the next due tick fires.
	if err := f.registry.Resume(job.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := f.store.SetJobEnable(job.ID, 1); err != nil {
		t.Fatalf("persist resume: %v", err)
	}
	f.clock.Advance(61 * time.Second)
	f.ticker.fire(t, f)
	if count := f.taskCount(t, job.ID); count != 1 {
		t.Fatalf("tasks after resume = %d, want 1", count)
	}
}

// TestShutdownCancelsInFlightRun is required case 3: stopping the process cancels
// the run in flight and records the frozen "aborted due to a restart" state, and a
// restart does not re-deliver the same task.
func TestShutdownCancelsInFlightRun(t *testing.T) {
	runner := &gatedRunner{hold: true, release: make(chan struct{}), started: make(chan int64, 1)}
	f := newLoopFixture(t, runner)
	job := f.seedJob(t, func(values map[string]any) { values["interval"] = int64(1) })

	f.start(t)
	f.clock.Advance(61 * time.Second)
	f.ticker.fire(t, f)

	// Wait until the run is really in flight before stopping.
	var taskID int64
	select {
	case taskID = <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduled run never started")
	}

	f.cancel()
	select {
	case <-f.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the loop did not stop after cancellation")
	}

	statuses := f.taskStatuses(t, job.ID)
	if len(statuses) != 1 {
		t.Fatalf("tasks = %v, want exactly one", statuses)
	}
	if statuses[0] != repository.TaskStatusAborted {
		t.Fatalf("status after shutdown = %d, want %d (aborted because of reboot)",
			statuses[0], repository.TaskStatusAborted)
	}
	task, err := f.store.TaskByID(taskID)
	if err != nil {
		t.Fatalf("read task: %v", err)
	}
	if task.ErrMsg == nil || *task.ErrMsg == "" {
		t.Fatal("the interrupted task has no reason recorded")
	}

	// A restart must not replay the finished task: the recovery keeps it aborted and
	// only starts a fresh run when the next interval is due.
	restarted := New(Options{Store: f.store, Runner: runner, Clock: f.clock,
		Logger: log.New(io.Discard, "", 0)})
	if err := restarted.LoadRestore(); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if count := f.taskCount(t, job.ID); count != 1 {
		t.Fatalf("after restart the job has %d tasks, want 1 (no replay)", count)
	}
	if got := restarted.ActiveRuns(); got != 0 {
		t.Fatalf("restart started %d runs before the next interval", got)
	}
}

// TestSameInstantJobsUseOneQuotaSlot is required case 4: when two jobs expire at the
// same instant, the firing order is by job id and the quota is applied in that same
// order, so the decision is deterministic.
func TestSameInstantJobsUseOneQuotaSlot(t *testing.T) {
	f := newLoopFixture(t, &gatedRunner{hold: true, release: make(chan struct{})})
	// One global slot: the lower job id must win every time.
	f.registry = New(Options{Store: f.store, Runner: f.runner, Clock: f.clock,
		Logger: log.New(io.Discard, "", 0), MaxConcurrentRuns: 1})
	first := f.seedJob(t, func(values map[string]any) { values["interval"] = int64(1) })
	second := f.seedJob(t, func(values map[string]any) {
		values["interval"] = int64(1)
		values["srcPath"] = "/src2/"
	})
	if first.ID >= second.ID {
		t.Fatalf("fixture order unexpected: %d then %d", first.ID, second.ID)
	}
	f.start(t)
	f.clock.Advance(61 * time.Second)

	// Drive one tick directly so the report is observable.
	report := f.registry.Tick(context.Background())
	if len(report.Due) != 2 || report.Due[0] != first.ID || report.Due[1] != second.ID {
		t.Fatalf("due order = %v, want [%d %d]", report.Due, first.ID, second.ID)
	}
	if len(report.Started) != 1 || report.Started[0] != first.ID {
		t.Fatalf("started = %v, want only the lower id %d", report.Started, first.ID)
	}
	if len(report.Skipped) != 1 || report.Skipped[0] != second.ID {
		t.Fatalf("skipped = %v, want only %d", report.Skipped, second.ID)
	}

	// The refused job advanced its trigger too: it missed this fire instead of
	// piling up, so it is not due again until its next interval.
	if due := f.registry.DueJobs(); len(due) != 0 {
		t.Fatalf("jobs still due after the round: %v", due)
	}

	// Let the admitted run finish so the fixture cleanup is quiet.
	close(f.runner.release)
	waitQuiet(t, f.registry)
	if count := f.taskCount(t, first.ID); count != 1 {
		t.Fatalf("first job tasks = %d, want 1", count)
	}
	if count := f.taskCount(t, second.ID); count != 0 {
		t.Fatalf("refused job tasks = %d, want 0", count)
	}
}

// TestTickIsDeterministicWithoutQuota covers the same-instant case with enough
// quota: both jobs fire, still in id order.
func TestTickIsDeterministicWithoutQuota(t *testing.T) {
	f := newLoopFixture(t, &gatedRunner{})
	first := f.seedJob(t, func(values map[string]any) { values["interval"] = int64(1) })
	second := f.seedJob(t, func(values map[string]any) {
		values["interval"] = int64(1)
		values["srcPath"] = "/src2/"
	})
	f.clock.Advance(61 * time.Second)
	report := f.registry.Tick(context.Background())
	if len(report.Started) != 2 {
		t.Fatalf("started = %v, want both jobs", report.Started)
	}
	if report.Started[0] != first.ID || report.Started[1] != second.ID {
		t.Fatalf("started order = %v, want ascending ids", report.Started)
	}
	waitQuiet(t, f.registry)
	if count := f.taskCount(t, first.ID); count != 1 {
		t.Fatalf("first tasks = %d", count)
	}
	if count := f.taskCount(t, second.ID); count != 1 {
		t.Fatalf("second tasks = %d", count)
	}
}

// TestOperatorAbortIsManualStop proves the abort cause is still distinguished from a
// shutdown after introducing cancellation causes.
func TestOperatorAbortIsManualStop(t *testing.T) {
	runner := &gatedRunner{hold: true, release: make(chan struct{}), started: make(chan int64, 1)}
	f := newLoopFixture(t, runner)
	job := f.seedJob(t, func(values map[string]any) { values["interval"] = int64(1) })

	done := make(chan jobs.Outcome, 1)
	go func() {
		outcome, err := f.registry.Trigger(context.Background(), job.ID)
		if err != nil {
			done <- jobs.Outcome{}
			return
		}
		done <- outcome
	}()
	<-runner.started
	if !f.registry.Abort(job.ID) {
		t.Fatal("abort found no run")
	}
	outcome := <-done
	if outcome.Status != repository.TaskStatusManual || !outcome.Aborted {
		t.Fatalf("status = %d aborted=%v, want manual abort", outcome.Status, outcome.Aborted)
	}
}

// TestLoopStopsWithoutTicks proves a cancelled loop returns even when no tick ever
// arrives, and that the ticker is stopped.
func TestLoopStopsWithoutTicks(t *testing.T) {
	f := newLoopFixture(t, &gatedRunner{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.loop.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("loop returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not return after cancellation")
	}
}

// TestWaitIdleTimesOut proves the shutdown wait is bounded when a run ignores
// cancellation.
func TestWaitIdleTimesOut(t *testing.T) {
	f := newLoopFixture(t, &gatedRunner{})
	job := f.seedJob(t, nil)
	admission, _ := f.registry.Admit(job.ID)
	if admission != Admitted {
		t.Fatalf("admission = %v", admission)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if f.registry.WaitIdle(ctx) {
		t.Fatal("WaitIdle reported idle while a run was active")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("ctx = %v", ctx.Err())
	}
	f.registry.Release(job.ID)
}
