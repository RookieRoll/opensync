package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"opensync/internal/jobs"
	"opensync/internal/repository"
)

// Run admission outcomes, mirroring jobClient.tryAcquireRun's return values.
type Admission int

const (
	// Admitted means this caller owns the job's run.
	Admitted Admission = iota
	// Busy means another run of the same job is in progress.
	Busy
	// Updating means a program update is in progress, so nothing may start.
	Updating
	// Queued reserves a manual run until a global run slot becomes available.
	Queued
)

// Sentinel errors are owned by internal/jobs (the use-case layer) so both packages
// report identical values; these aliases keep scheduler call sites readable.
var (
	ErrJobRunning    = jobs.ErrJobRunning
	ErrDisabledJob   = jobs.ErrDisabledJob
	ErrManualJob     = jobs.ErrManualJob
	ErrNoJobForRun   = jobs.ErrNoJobForRun
	ErrResumeLostJob = jobs.ErrResumeLostJob
	ErrUpdateBusy    = jobs.ErrUpdateBusy
)

// JobStatus is the in-memory scheduling state of one job. It is the Go analogue
// of a jobClient: the database rows stay the source of truth, this is the live
// scheduling and run state.
type JobStatus struct {
	job          repository.Job
	mu           sync.Mutex
	firstSync    int64
	scanFinished bool
	fileRetry    bool
	items        map[jobs.ItemKey]jobs.Item
	running      bool
	taskID       int64
	trigger      Trigger
	removed      bool
}

// Snapshot returns the job row the scheduler currently holds.
func (s *JobStatus) Snapshot() repository.Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.job
}

// Job satisfies jobs.Scheduled.
func (s *JobStatus) Job() repository.Job { return s.Snapshot() }

// RunningTaskID satisfies jobs.Scheduled: the scheduler sets it when a run starts.
func (s *JobStatus) RunningTaskID() (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.taskID == 0 {
		return 0, false
	}
	return s.taskID, true
}

func (s *JobStatus) RunFlags(taskID int64) (bool, bool, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taskID != taskID {
		return false, false, 0
	}
	return s.scanFinished, s.fileRetry, s.firstSync
}

// Running reports whether a run is in progress.
func (s *JobStatus) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Removed reports whether the job was deleted while it was registered.
func (s *JobStatus) Removed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removed
}

// Trigger returns the current trigger plan.
func (s *JobStatus) Trigger() Trigger {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trigger
}

// Registry owns the in-memory scheduling state of every job and the process-wide
// run quota.
//
// Quota model:
//   - at most one run per job (the frozen per-job run lock),
//   - at most MaxConcurrentRuns runs across all jobs (new),
//   - a program update blocks every new run (frozen beginProgramUpdate).
type CompletionHook func(repository.Job, jobs.Outcome, map[string]int64, map[string]any)

type Registry struct {
	completed CompletionHook
	retryMu   sync.Mutex
	retries   map[int64]*retryQueue
	store     *repository.Store
	runner    jobs.SyncRunner
	clock     Clock
	logger    *log.Logger
	nowFn     func() time.Time
	timeout   time.Duration
	maxRuns   int
	mu        sync.Mutex
	entries   map[int64]*JobStatus
	active    int
	waiting   int
	updating  bool
	running   map[int64]*runHandle
	// waiters receive a wake-up when a run slot frees, so a queued manual trigger
	// does not poll.
	slots chan struct{}
}

type runHandle struct {
	taskID int64
	// cancelCause records why a run was stopped; a shutdown maps to the frozen
	// "aborted due to a restart" state, an operator abort to "aborted by hand".
	stop context.CancelCauseFunc
	done chan struct{}
}

func (h *runHandle) cancelCause(cause error) {
	if h.stop != nil {
		h.stop(cause)
	}
}

// Options configures a Registry.
type Options struct {
	Completed CompletionHook
	Store     *repository.Store
	Runner    jobs.SyncRunner
	Clock     Clock
	Logger    *log.Logger
	// TaskTimeout is the frozen "timeout" setting (hours); zero means no limit.
	TaskTimeout time.Duration
	// MaxConcurrentRuns bounds concurrent runs across all jobs; <=0 uses 8.
	MaxConcurrentRuns int
}

// The frozen scheduler used a 20-thread pool; the job-level quota is one run per
// job, so this only bounds how many different jobs may run at once.
const defaultMaxConcurrentRuns = 8

// New builds a registry.
func New(opts Options) *Registry {
	if opts.Clock == nil {
		opts.Clock = RealClock{}
	}
	if opts.Runner == nil {
		opts.Runner = jobs.UnimplementedRunner{}
	}
	if opts.MaxConcurrentRuns <= 0 {
		opts.MaxConcurrentRuns = defaultMaxConcurrentRuns
	}
	r := &Registry{
		completed: opts.Completed,
		store:     opts.Store,
		runner:    opts.Runner,
		clock:     opts.Clock,
		logger:    opts.Logger,
		timeout:   opts.TaskTimeout,
		maxRuns:   opts.MaxConcurrentRuns,
		entries:   map[int64]*JobStatus{},
		retries:   map[int64]*retryQueue{},
		running:   map[int64]*runHandle{},
		slots:     make(chan struct{}),
	}
	if r.logger == nil {
		r.logger = log.New(discard{}, "", 0)
	}
	return r
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// Admit tries to reserve a run for one job. It mirrors jobClient.tryAcquireRun:
// an update in progress wins over a busy job, and the reservation is the only way
// to start a run.
func (r *Registry) Admit(jobID int64) (Admission, *JobStatus) {
	return r.admit(jobID, false)
}

func (r *Registry) admit(jobID int64, queue bool) (Admission, *JobStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updating {
		return Updating, nil
	}
	status, ok := r.entries[jobID]
	if !ok {
		return Busy, nil
	}
	status.mu.Lock()
	defer status.mu.Unlock()
	if status.running {
		return Busy, nil
	}
	admission := Admitted
	if r.active-r.waiting >= r.maxRuns {
		if !queue {
			return Busy, nil
		}
		admission = Queued
		r.waiting++
	}
	status.running = true
	r.active++
	return admission, status
}

// Release returns a run slot. It must be called exactly once per admitted run.
func (r *Registry) Release(jobID int64) {
	r.mu.Lock()
	if status, ok := r.entries[jobID]; ok {
		status.mu.Lock()
		status.running = false
		status.mu.Unlock()
	}
	if r.active > 0 {
		r.active--
	}
	close(r.slots)
	r.slots = make(chan struct{})
	r.mu.Unlock()
}

// ActiveRuns reports how many runs currently hold a slot.
func (r *Registry) ActiveRuns() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active
}

// BeginProgramUpdate blocks new runs, mirroring jobClient.beginProgramUpdate:
// it refuses while any run is in progress.
func (r *Registry) BeginProgramUpdate() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updating || r.active > 0 {
		return ErrUpdateBusy
	}
	r.updating = true
	return nil
}

// CancelProgramUpdate lifts the block.
func (r *Registry) CancelProgramUpdate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updating = false
}

// Register adds a job to the schedule and computes its trigger.
func (r *Registry) Register(job repository.Job) error {
	_, err := r.RegisterStatus(job)
	return err
}

// RegisterStatus is Register plus the live status handle.
func (r *Registry) RegisterStatus(job repository.Job) (*JobStatus, error) {
	trigger, err := Plan(&job, r.clock)
	if err != nil {
		return nil, err
	}
	status := &JobStatus{job: job, trigger: trigger}
	r.mu.Lock()
	r.entries[job.ID] = status
	r.mu.Unlock()
	return status, nil
}

// Unregister drops a job from the schedule.
func (r *Registry) Unregister(jobID int64) {
	r.mu.Lock()
	if status, ok := r.entries[jobID]; ok {
		status.mu.Lock()
		status.removed = true
		status.mu.Unlock()
	}
	delete(r.entries, jobID)
	handle := r.running[jobID]
	if handle != nil {
		handle.cancelCause(ErrAbortedByOperator)
	}
	r.mu.Unlock()
	if handle != nil {
		<-handle.done
	}
}

// Lookup returns the live status of one job as the read-only view use cases see.
func (r *Registry) Lookup(jobID int64) (jobs.Scheduled, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, ok := r.entries[jobID]
	if !ok {
		return nil, false
	}
	return status, true
}

// Status returns the live status handle (scheduler-internal and test callers).
func (r *Registry) Status(jobID int64) (*JobStatus, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, ok := r.entries[jobID]
	return status, ok
}

// Entries lists every registered job id.
func (r *Registry) Entries() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]int64, 0, len(r.entries))
	for id := range r.entries {
		ids = append(ids, id)
	}
	return ids
}

// EditJob keeps the database update and schedule replacement serialized with
// admission. The callback performs only the short SQLite update.
func (r *Registry) EditJob(jobID int64, update func(repository.Job) (repository.Job, error)) (repository.Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status := r.entries[jobID]
	if status == nil {
		return repository.Job{}, repository.ErrJobNotFound
	}
	if status.running {
		return repository.Job{}, ErrJobRunning
	}
	job, err := update(status.Snapshot())
	if err != nil {
		return repository.Job{}, err
	}
	trigger, err := Plan(&job, r.clock)
	if err != nil {
		return repository.Job{}, err
	}
	r.entries[jobID] = &JobStatus{job: job, trigger: trigger}
	return job, nil
}

// ReplaceJob swaps the configuration of an idle job. It refuses while the job
// runs (job_running_cannot_edit) so a run never observes half-applied settings.
func (r *Registry) ReplaceJob(job repository.Job) error {
	_, err := r.ReplaceJobStatus(job)
	return err
}

// ReplaceJobStatus is ReplaceJob plus the live status handle.
func (r *Registry) ReplaceJobStatus(job repository.Job) (*JobStatus, error) {
	trigger, err := Plan(&job, r.clock)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.entries[job.ID]; ok && existing.running {
		return nil, ErrJobRunning
	}
	status := &JobStatus{job: job, trigger: trigger}
	r.entries[job.ID] = status
	return status, nil
}

// Pause records the disabled state of a job: the trigger keeps existing but has
// no next run, so a scheduler that already queued a callback cannot fire it.
func (r *Registry) Pause(jobID int64) error {
	r.mu.Lock()
	status, ok := r.entries[jobID]
	r.mu.Unlock()
	if !ok {
		return repository.ErrJobNotFound
	}
	status.mu.Lock()
	manualOnly := status.job.IsCron == 2
	status.mu.Unlock()
	if manualOnly {
		return ErrManualJob
	}
	status.mu.Lock()
	status.job.Enable = 0
	status.trigger.Next = time.Time{}
	status.trigger.Paused = true
	status.mu.Unlock()
	r.cancelRun(jobID)
	return nil
}

// Resume clears the paused state.
func (r *Registry) Resume(jobID int64) error {
	r.mu.Lock()
	status, ok := r.entries[jobID]
	r.mu.Unlock()
	if !ok {
		return ErrResumeLostJob
	}
	job := status.Snapshot()
	job.Enable = 1
	trigger, err := Plan(&job, r.clock)
	if err != nil {
		return err
	}
	status.mu.Lock()
	status.job.Enable = 1
	status.trigger = trigger
	status.mu.Unlock()
	return nil
}

// TrackRun records the task id of the run in progress so abort and timeout can
// reach it, and so a deleted job can clean up after itself.
func (r *Registry) TrackRun(jobID, taskID int64, cancel context.CancelCauseFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[jobID]; !exists {
		cancel(ErrAbortedByOperator)
		return
	}
	if previous, ok := r.running[jobID]; ok {
		previous.cancelCause(ErrJobSuperseded)
		close(previous.done)
	}
	r.running[jobID] = &runHandle{taskID: taskID, stop: cancel, done: make(chan struct{})}
	if status, ok := r.entries[jobID]; ok {
		status.mu.Lock()
		status.taskID = taskID
		status.items = make(map[jobs.ItemKey]jobs.Item)
		status.scanFinished = false
		status.firstSync = 0
		status.fileRetry = false
		status.mu.Unlock()
	}
}

// FinishRun clears the tracked run.
func (r *Registry) FinishRun(jobID int64) {
	r.mu.Lock()
	handle, ok := r.running[jobID]
	if ok {
		delete(r.running, jobID)
		close(handle.done)
	}
	if status, ok := r.entries[jobID]; ok {
		status.mu.Lock()
		status.taskID = 0
		status.items = nil
		status.mu.Unlock()
	}
	r.mu.Unlock()
}

// Abort cancels the run in progress (jobClient.abortJob). It reports whether a run
// was cancelled.
func (r *Registry) Abort(jobID int64) bool { return r.cancelRun(jobID) }

func (r *Registry) AbortTask(jobID, taskID int64) bool {
	return taskID > 0 && r.cancelRunByID(jobID, taskID)
}

func (r *Registry) cancelRun(jobID int64) bool {
	return r.cancelRunByID(jobID, 0)
}

func (r *Registry) cancelRunByID(jobID, taskID int64) bool {
	r.mu.Lock()
	handle, ok := r.running[jobID]
	r.mu.Unlock()
	if !ok || (taskID != 0 && handle.taskID != taskID) {
		return false
	}
	// An operator abort is the frozen "aborted by hand" case.
	handle.cancelCause(ErrAbortedByOperator)
	return true
}

// ErrAbortedByOperator is the cancellation cause of an operator abort (status 7).
var ErrAbortedByOperator = errors.New("aborted_by_operator")

// ErrJobSuperseded is the cause used when a new run replaces a tracked one.
var ErrJobSuperseded = errors.New("run_superseded")

// RunningTaskID reports the task id of the run in progress, if any.
func (r *Registry) RunningTaskID(jobID int64) (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	handle, ok := r.running[jobID]
	if !ok {
		return 0, false
	}
	return handle.taskID, true
}

// Timeout reports the configured task timeout (zero means unlimited).
func (r *Registry) Timeout() time.Duration { return r.timeout }

// Now reports the scheduler clock as a second timestamp.
func (r *Registry) Now() int64 { return r.clock.Now().Unix() }

// Store exposes the repository for the use cases.
func (r *Registry) Store() *repository.Store { return r.store }

// Runner exposes the sync runner (tests substitute it).
func (r *Registry) Runner() jobs.SyncRunner { return r.runner }

// LoadRestore rebuilds the in-memory state after a process restart and applies
// the frozen recovery: unfinished tasks become "aborted due to reboot", orphan rows
// are dropped, interrupted link deliveries are failed, and every job is
// re-registered with its persisted enable flag (a paused job stays paused).
func (r *Registry) LoadRestore() error {
	if removed, err := r.store.DeleteOrphanRows(); err != nil {
		return fmt.Errorf("cleanup orphan rows: %w", err)
	} else if removed > 0 {
		r.logger.Printf("已清理 %d 条无主任务记录", removed)
	}
	if err := r.store.AbortUnfinishedTasks(); err != nil {
		return fmt.Errorf("abort unfinished tasks: %w", err)
	}
	if err := r.store.RecoverInterruptedDispatches(); err != nil {
		return fmt.Errorf("recover interrupted dispatches: %w", err)
	}
	jobs, err := r.store.AllJobs()
	if err != nil {
		return fmt.Errorf("load jobs: %w", err)
	}
	for _, job := range jobs {
		if err := r.Register(job); err != nil {
			r.logger.Printf("job %d could not be scheduled: %v", job.ID, err)
		}
	}
	return nil
}

// DueJobs lists the jobs whose trigger fires at or before now, in registration
// order. A paused job is never due.
func (r *Registry) DueJobs() []int64 {
	now := r.clock.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	var due []int64
	for id, status := range r.entries {
		status.mu.Lock()
		if !status.trigger.Paused && !status.trigger.Next.IsZero() && !status.trigger.Next.After(now) {
			due = append(due, id)
		}
		status.mu.Unlock()
	}
	// Map iteration is random; firing order must be stable so two jobs expiring at
	// the same instant always resolve the same way.
	sort.Slice(due, func(a, b int) bool { return due[a] < due[b] })
	return due
}

// AdvanceTrigger moves the trigger of one job past its current fire time, so a
// completed interval run does not fire again immediately.
func (r *Registry) AdvanceTrigger(jobID int64) {
	r.mu.Lock()
	status, ok := r.entries[jobID]
	r.mu.Unlock()
	if !ok {
		return
	}
	status.mu.Lock()
	defer status.mu.Unlock()
	if status.trigger.Paused {
		return
	}
	if status.trigger.Kind == "interval" && status.trigger.Interval > 0 {
		status.trigger.Next = r.clock.Now().Add(status.trigger.Interval)
		return
	}
	if status.trigger.cron != nil {
		// Tick may run exactly at the scheduled second. Advance beyond it
		// and clear Next when the schedule has no remaining occurrences.
		after := r.clock.Now()
		if !after.After(status.trigger.Next) {
			after = status.trigger.Next
		}
		status.trigger.Next = status.trigger.cron.Next(after.Add(time.Nanosecond))
	}
}
