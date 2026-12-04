package jobs

import (
	"context"
	"errors"

	"opensync/internal/repository"
)

// This file is the contract between the job use cases (this package) and the
// scheduler (internal/scheduler). The dependency points one way: the scheduler
// imports the job types, and the use cases only see this interface.

// Outcome identifies a started task or describes the terminal result of a run.
type Outcome struct {
	TaskID int64
	// Status is the current or terminal job_task status.
	Status int64
	// ErrMsg is the stored failure reason (nil on success).
	ErrMsg *string
	// Items is the per-file result set the task recorded.
	Items []Item
	// Aborted reports whether the run stopped because it was cancelled.
	Aborted bool
	// TimedOut reports whether the run stopped because of the task timeout.
	TimedOut bool
	// CommitErr is set when the terminal state could not be persisted. The run is then
	// reported as failed even if the sync body itself succeeded, because nothing about
	// it reached the database.
	CommitErr error
}

// Scheduler is everything the job use cases need from the scheduler: keeping the
// in-memory schedule in sync with the stored jobs, and starting or cancelling runs.
type Scheduler interface {
	RetryFiles(jobID int64, req RetryRequest) (map[string]any, error)
	LiveRetry(retryID, itemID int64) (map[string]any, bool)
	// Register adds a job to the schedule (it fails when its trigger cannot be
	// built, e.g. a missing interval).
	Register(job repository.Job) error
	// ReplaceJob swaps the configuration of an idle job; it fails while the job
	// runs.
	ReplaceJob(job repository.Job) error
	// EditJob excludes run admission while persisting an idle job's new configuration.
	EditJob(jobID int64, update func(repository.Job) (repository.Job, error)) (repository.Job, error)
	// Unregister forgets a job that was deleted.
	Unregister(jobID int64)
	// Lookup reports whether a job is scheduled.
	Lookup(jobID int64) (Scheduled, bool)
	// Pause stops future fires; it refuses a manual-only job.
	Pause(jobID int64) error
	// Resume re-enables the trigger.
	Resume(jobID int64) error
	// Abort cancels the run in progress, if any.
	Abort(jobID int64) bool
	// AbortTask cancels only the named execution of the job.
	AbortTask(jobID, taskID int64) bool
	// Trigger starts one run, holding the per-job quota for its duration.
	Trigger(ctx context.Context, jobID int64) (Outcome, error)
	// Start tracks a manual run, waiting for execution capacity in the background.
	Start(ctx context.Context, jobID int64) (Outcome, error)
	// ReadTaskItems reads the tracked run without copying its complete file list.
	ReadTaskItems(jobID, taskID int64, read func(map[ItemKey]Item, []map[string]any, bool) error) error
}

// Scheduled is the read-only view of one scheduled job.
type Scheduled interface {
	// Job returns the job row the scheduler holds.
	Job() repository.Job
	// Running reports whether a run is in progress.
	Running() bool
	// RunningTaskID reports the task id of the run in progress.
	RunningTaskID() (int64, bool)
	RunFlags(taskID int64) (scanFinished, fileRetry bool, firstSync int64)
}

// Admission and scheduling sentinel errors. They carry locale keys so the HTTP
// layer translates them exactly like the frozen G('...') calls.
var (
	// ErrJobRunning is G('job_running'): a run of the same job is in progress.
	ErrJobRunning = errors.New("job_running")
	// ErrDisabledJob is G('disabled_job_cannot_run').
	ErrDisabledJob = errors.New("disabled_job_cannot_run")
	// ErrManualJob is G('cannot_disable_manual_job').
	ErrManualJob = errors.New("cannot_disable_manual_job")
	// ErrNoJobForRun is G('no_job_for_run').
	ErrNoJobForRun = errors.New("no_job_for_run")
	// ErrResumeLostJob is G('cannot_resume_lost_job').
	ErrResumeLostJob = errors.New("cannot_resume_lost_job")
	// ErrUpdateBusy is G('update_busy'): a program update is in progress.
	ErrUpdateBusy = errors.New("update_busy")
)
