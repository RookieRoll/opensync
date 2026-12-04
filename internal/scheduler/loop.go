package scheduler

import (
	"context"
	"errors"
	"log"
	"sort"
	"time"

	"opensync/internal/repository"
)

// ErrShuttingDown is the cancellation cause used when the process stops. A run
// cancelled this way is recorded as "aborted due to a restart" (status 4), which is
// the state the frozen implementation leaves behind and repairs on the next start.
var ErrShuttingDown = errors.New("scheduler_shutting_down")

// TickReport is what one scheduling round did. It exists so the loop and its tests
// can assert what fired without reading logs.
type TickReport struct {
	// Due lists the job ids whose trigger was due, in firing order.
	Due []int64
	// Started lists the job ids this round admitted and started.
	Started []int64
	// Skipped lists the due job ids that could not start (busy, or over quota).
	Skipped []int64
	// Dispatched is the number of link deliveries claimed this round.
	Dispatched int
}

// Tick performs one scheduling round.
//
// Ordering and quota semantics:
//   - due jobs are handled in ascending job-id order, so two jobs expiring at the
//     same instant always produce the same decision;
//   - each due job's trigger advances exactly once per fire, whether or not the run
//     is admitted, so a job that is still busy (or refused by the quota) simply
//     misses that fire instead of piling up;
//   - admitted runs execute concurrently on their own goroutines, bounded by the
//     registry quota, and use runCtx so they outlive the tick but stop on shutdown;
//   - link deliveries are then claimed and executed (the frozen dispatchDue path).
//
// Tick never blocks on a run: a slow transfer must not delay the next trigger check.
func (r *Registry) Tick(runCtx context.Context) TickReport {
	report := TickReport{}
	for _, jobID := range r.DueJobs() {
		report.Due = append(report.Due, jobID)
		// Advance before admitting: a missed fire is missed, never replayed.
		r.AdvanceTrigger(jobID)
		admission, status := r.Admit(jobID)
		if admission != Admitted || status == nil {
			if status != nil {
				r.Release(jobID)
			}
			report.Skipped = append(report.Skipped, jobID)
			r.logger.Printf("job %d was due but not started (admission %d)", jobID, admission)
			continue
		}
		job := status.Snapshot()
		report.Started = append(report.Started, jobID)
		go func(jobID int64, job repository.Job) {
			defer r.Release(jobID)
			outcome, err := r.StartRun(runCtx, jobID, job)
			if err != nil {
				r.logger.Printf("job %d scheduled run failed to start: %v", jobID, err)
				return
			}
			r.logger.Printf("job %d scheduled run %s", jobID, DescribeOutcome(outcome))
		}(jobID, job)
	}
	report.Dispatched = r.DispatchDue()
	return report
}

// Ticker delivers one tick per period. It is an interface so tests can drive the
// loop without waiting on real time.
type Ticker interface {
	C() <-chan time.Time
	Stop()
}

type realTicker struct{ ticker *time.Ticker }

func (t *realTicker) C() <-chan time.Time { return t.ticker.C }
func (t *realTicker) Stop()               { t.ticker.Stop() }

// DefaultTickInterval is how often the loop checks for due jobs. It bounds the
// scheduling accuracy; the frozen APScheduler resolved to roughly a second too.
const DefaultTickInterval = time.Second

// LoopOptions configures the periodic scheduler.
//
// Production uses a real ticker; tests inject NewTicker with a channel they
// control, so a test can advance a ManualClock and deliver exactly one tick
// without sleeping.
type LoopOptions struct {
	Registry *Registry
	// Interval between ticks; <= 0 uses DefaultTickInterval.
	Interval time.Duration
	// NewTicker builds the tick source; nil uses time.NewTicker.
	NewTicker func(time.Duration) Ticker
	Logger    *log.Logger
	// ShutdownTimeout bounds how long shutdown waits for in-flight runs to record
	// their terminal state. <= 0 uses 10 seconds.
	ShutdownTimeout time.Duration
	// OnTick, when set, receives the report of every completed round. It is the
	// observation point used by tests to synchronise on a tick without sleeping, and
	// it must not block.
	OnTick func(TickReport)
}

// Loop runs the scheduler until its context is cancelled, then shuts the runs down.
type Loop struct {
	registry        *Registry
	interval        time.Duration
	newTicker       func(time.Duration) Ticker
	logger          *log.Logger
	shutdownTimeout time.Duration
	onTick          func(TickReport)
}

// NewLoop builds the periodic scheduler.
func NewLoop(opts LoopOptions) *Loop {
	interval := opts.Interval
	if interval <= 0 {
		interval = DefaultTickInterval
	}
	newTicker := opts.NewTicker
	if newTicker == nil {
		newTicker = func(d time.Duration) Ticker { return &realTicker{ticker: time.NewTicker(d)} }
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.New(discard{}, "", 0)
	}
	shutdown := opts.ShutdownTimeout
	if shutdown <= 0 {
		shutdown = 10 * time.Second
	}
	return &Loop{registry: opts.Registry, interval: interval, newTicker: newTicker,
		logger: logger, shutdownTimeout: shutdown, onTick: opts.OnTick}
}

// Run ticks until ctx is cancelled, then returns after the runs in flight have
// recorded their terminal state.
//
// Shutdown sequence, in order:
//  1. the ticker stops, so no new trigger is accepted;
//  2. the run context is cancelled with ErrShuttingDown, so in-flight runs stop;
//  3. the loop waits (bounded by ShutdownTimeout) for them to commit. A run that
//     ignores cancellation is left to the next start, which marks it aborted.
func (l *Loop) Run(ctx context.Context) error {
	// The run context deliberately does NOT derive from ctx: a derived context would
	// inherit the parent's "context canceled" cause the moment the caller cancels, and
	// our shutdown cause would then be ignored (CancelCauseFunc only records the first
	// cause). An independent context keeps the shutdown reason observable to the runs.
	tickCtx, stopRuns := context.WithCancelCause(context.Background())
	defer stopRuns(nil)

	ticker := l.newTicker(l.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return l.shutdown(tickCtx, stopRuns)
		case _, ok := <-ticker.C():
			if !ok {
				return l.shutdown(tickCtx, stopRuns)
			}
			report := l.registry.Tick(tickCtx)
			if l.onTick != nil {
				l.onTick(report)
			}
			if len(report.Started) > 0 || report.Dispatched > 0 {
				l.logger.Printf("scheduler tick: started %v, skipped %v, dispatched %d",
					report.Started, report.Skipped, report.Dispatched)
			}
		}
	}
}

// shutdown stops admissions, cancels the runs in flight and waits for them.
func (l *Loop) shutdown(tickCtx context.Context, stopRuns context.CancelCauseFunc) error {
	// Cause the in-flight runs to stop with the shutdown reason.
	stopRuns(ErrShuttingDown)
	// Belt and braces: also cancel every tracked run directly, in case one started
	// from a path that did not derive from tickCtx.
	l.registry.CancelAllRuns(ErrShuttingDown)

	// WaitIdle polls a counter, so it needs a real deadline, not the cancelled tick
	// context: the point of the wait is that the runs are still finishing.
	waitDeadline := time.Now().Add(l.shutdownTimeout)
	for l.registry.ActiveRuns() > 0 {
		if time.Now().After(waitDeadline) {
			l.logger.Printf("scheduler shutdown timed out with %d run(s) still active; "+
				"they will be marked aborted on the next start", l.registry.ActiveRuns())
			return context.DeadlineExceeded
		}
		// Yield between checks; shutdown is bounded and runs poll a counter, not the
		// database.
		time.Sleep(2 * time.Millisecond)
	}
	_ = tickCtx
	l.logger.Print("scheduler stopped")
	return nil
}

// CancelAllRuns cancels every run currently in flight with the given cause.
func (r *Registry) CancelAllRuns(cause error) {
	r.mu.Lock()
	handles := make([]*runHandle, 0, len(r.running))
	for _, handle := range r.running {
		handles = append(handles, handle)
	}
	r.mu.Unlock()
	for _, handle := range handles {
		handle.cancelCause(cause)
	}
}

// WaitIdle blocks until no run holds a slot, or ctx is done. It reports whether the
// registry became idle.
func (r *Registry) WaitIdle(ctx context.Context) bool {
	for {
		r.mu.Lock()
		idle, slots := r.active == 0, r.slots
		r.mu.Unlock()
		if idle {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-slots:
		}
	}
}

// sortIDs returns the ids in ascending order, so a scheduling round is
// deterministic.
func sortIDs(ids []int64) []int64 {
	sorted := append([]int64{}, ids...)
	sort.Slice(sorted, func(a, b int) bool { return sorted[a] < sorted[b] })
	return sorted
}
