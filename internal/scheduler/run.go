package scheduler

import (
	"context"
	"errors"
	"fmt"

	"opensync/internal/jobs"
	"opensync/internal/repository"
)

// RunOutcome is the terminal decision for one task. It is the same value the job
// use cases see, so there is exactly one outcome type across the boundary.
type RunOutcome = jobs.Outcome

// Trigger admits one run of a job, executes it synchronously and releases the
// slot. Manual starts share its per-job reservation and global execution limit.
//
// Transaction discipline (v0.2 requirement): the task row is created and the
// terminal transition committed in two short transactions. No transaction is open
// while the runner performs file transfers or network waits, and the runner only
// writes through Ticket.Report, which is one small transaction per file.
func (r *Registry) Trigger(ctx context.Context, jobID int64) (RunOutcome, error) {
	admission, status := r.Admit(jobID)
	switch admission {
	case Busy:
		return RunOutcome{}, ErrJobRunning
	case Updating:
		return RunOutcome{}, ErrUpdateBusy
	}
	if status == nil {
		return RunOutcome{}, repository.ErrJobNotFound
	}
	defer r.Release(jobID)
	return r.StartRun(ctx, jobID, status.Snapshot())
}

// Start registers a manual run before returning, without waiting for transfers.
func (r *Registry) Start(ctx context.Context, jobID int64) (RunOutcome, error) {
	admission, status := r.admit(jobID, true)
	switch admission {
	case Busy:
		return RunOutcome{}, ErrJobRunning
	case Updating:
		return RunOutcome{}, ErrUpdateBusy
	}
	if status == nil {
		return RunOutcome{}, repository.ErrJobNotFound
	}
	job := status.Snapshot()
	queued := admission == Queued
	taskStatus := int64(repository.TaskStatusRunning)
	if queued {
		taskStatus = repository.TaskStatusWaiting
	}
	taskID, err := r.createTask(jobID, job, taskStatus)
	if err != nil {
		if queued {
			r.mu.Lock()
			r.waiting--
			r.mu.Unlock()
		}
		r.Release(jobID)
		return RunOutcome{}, err
	}
	ready := make(chan struct{})
	go func() {
		defer r.Release(jobID)
		r.execute(ctx, job, taskID, nil, ready, queued)
	}()
	<-ready
	return RunOutcome{TaskID: taskID, Status: taskStatus}, nil
}

func (r *Registry) createTask(jobID int64, job repository.Job, status int64) (int64, error) {
	if job.Enable != 1 {
		return 0, ErrDisabledJob
	}
	r.mu.Lock()
	if _, exists := r.entries[jobID]; !exists {
		r.mu.Unlock()
		return 0, repository.ErrJobNotFound
	}
	taskID, err := r.store.InsertTask(jobID, r.clock.Now().Unix(), status, 0)
	r.mu.Unlock()
	return taskID, err
}

// StartRun executes one run for an already admitted job.
func (r *Registry) StartRun(ctx context.Context, jobID int64, job repository.Job) (RunOutcome, error) {
	taskID, err := r.createTask(jobID, job, repository.TaskStatusRunning)
	if err != nil {
		return RunOutcome{}, err
	}
	return r.execute(ctx, job, taskID, nil, nil, false), nil
}

// waitForSlot retains the per-job reservation while waiting for global capacity.
func (r *Registry) waitForSlot(ctx context.Context) error {
	for {
		r.mu.Lock()
		err := ctx.Err()
		if err != nil || r.active-r.waiting < r.maxRuns {
			r.waiting--
			r.mu.Unlock()
			return err
		}
		slots := r.slots
		r.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-slots:
		}
	}
}

// execute performs one run and commits its terminal transition.
func (r *Registry) execute(parent context.Context, job repository.Job, taskID int64, retry *retryQueue, ready chan<- struct{}, queued bool) RunOutcome {
	// A cancel *cause* is kept so the terminal status can distinguish an operator
	// abort (status 7) from a process shutdown (status 4).
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	r.TrackRun(job.ID, taskID, cancel)
	defer r.FinishRun(job.ID)
	if ready != nil {
		close(ready)
	}
	var startErr error
	if queued {
		startErr = r.waitForSlot(ctx)
		if startErr == nil {
			startErr = r.store.StartWaitingTask(taskID, r.clock.Now().Unix())
		}
	}
	if r.timeout > 0 {
		var cancelTimeout context.CancelFunc
		ctx, cancelTimeout = context.WithTimeoutCause(ctx, r.timeout, context.DeadlineExceeded)
		defer cancelTimeout()
	}

	state, _ := r.Status(job.ID)
	if state == nil {
		cancel(ErrAbortedByOperator)
	}
	ticket := jobs.Ticket{
		Progress: func(item jobs.Item) {
			if state != nil {
				state.mu.Lock()
				if state.taskID == taskID {
					if state.firstSync == 0 && item.Status == repository.ItemStatusRunning {
						state.firstSync = r.Now()
					}
					state.items[item.Key()] = item
				}
				state.mu.Unlock()
			}
			if retry != nil && item.Progress != nil {
				r.retryMu.Lock()
				retry.progress = *item.Progress
				r.retryMu.Unlock()
			}
		},
		ScanFinished: func() {
			if s := state; s != nil {
				s.mu.Lock()
				if s.taskID == taskID {
					s.scanFinished = true
				}
				s.mu.Unlock()
			}
		},
		Job:      job,
		TaskID:   taskID,
		Identity: jobs.IdentityOf(job),
		Now:      func() int64 { return r.clock.Now().Unix() },
		Snapshot: func() (jobs.SnapshotIdentity, error) {
			current, err := r.store.JobByID(job.ID)
			if err != nil {
				return jobs.SnapshotIdentity{}, err
			}
			return jobs.IdentityOf(current), nil
		},
		Report: func(item jobs.Item) error {
			// One delivered file is committed on its own, so a crash never loses more
			// than the file in flight. No transaction spans the transfer itself. The
			// write is an upsert, so the final commit below can safely re-send the same
			// items without duplicating rows.
			err := r.store.UpsertTaskItems([]map[string]any{itemRow(item, taskID)})
			if state != nil && err == nil {
				state.mu.Lock()
				// Retain the run's known files until FinishRun. The paged live view
				// can then read memory without reloading all completed rows from SQL.
				state.items[item.Key()] = item
				state.mu.Unlock()
			}
			return err
		},
	}

	if retry != nil {
		if state != nil {
			state.mu.Lock()
			state.fileRetry = true
			state.scanFinished = true
			state.mu.Unlock()
		}
		ticket.NextRetry = func() map[string]any { return r.nextRetry(ctx, retry) }
		ticket.FinishRetry = func(id, status int64, message, reason *string) error {
			return r.store.SaveFileRetryResult(taskID, id, status, message, reason)
		}
		retry.ctx = ctx
		close(retry.ready)
	}
	var result jobs.Result
	runErr := startErr
	if runErr == nil {
		runErr = ctx.Err()
	}
	if runErr == nil {
		result, runErr = r.runner.Run(ctx, ticket)
	}
	if retry != nil {
		r.retryMu.Lock()
		retry.closed = true
		r.retryMu.Unlock()
	}

	if state == nil || state.Removed() {
		err := errors.Join(r.store.DeleteTaskItemsOfTask(taskID), r.store.DeleteTaskRow(taskID))
		return RunOutcome{TaskID: taskID, Status: repository.TaskStatusManual, Aborted: true, CommitErr: err}
	}

	outcome := RunOutcome{TaskID: taskID, Items: result.Items}
	// The cause tells the three cancellation shapes apart: a process shutdown is the
	// frozen "aborted due to a restart" (4, repaired by the next start), an operator
	// abort is "aborted by hand" (7), and the task timeout is 5.
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, ErrShuttingDown):
		outcome.Status = repository.TaskStatusAborted
		outcome.Aborted = true
		outcome.ErrMsg = stringPtr("scheduler_shutting_down")
	case errors.Is(cause, ErrAbortedByOperator), errors.Is(runErr, ErrAbortedByOperator):
		outcome.Status = repository.TaskStatusManual
		outcome.Aborted = true
		outcome.ErrMsg = stringPtr("copy_interrupted")
	case errors.Is(cause, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		outcome.Status = repository.TaskStatusTimeout
		outcome.TimedOut = true
		outcome.ErrMsg = stringPtr("task_timeout")
	case runErr != nil:
		outcome.Status = repository.TaskStatusFailed
		outcome.ErrMsg = stringPtr(runErr.Error())
	case result.Status != 0:
		outcome.Status = result.Status
	default:
		// A run whose items all succeeded is a success; any failed item makes it a
		// partial failure (status 3), which is what the frozen exit rules record.
		outcome.Status = repository.TaskStatusSuccess
		for _, item := range result.Items {
			if item.Status != repository.ItemStatusSuccess {
				outcome.Status = repository.TaskStatusPartial
				break
			}
		}
	}

	if err := r.commitOutcome(job, taskID, result, outcome, retry == nil); err != nil {
		// A task whose terminal state could not be persisted must never be reported as
		// a success: the run is surfaced as a failure with the persistence error, and the
		// stored row stays "running" so the next start repairs it (status 4).
		r.logger.Printf("job %d task %d could not be committed: %v", job.ID, taskID, err)
		outcome.Status = repository.TaskStatusFailed
		outcome.ErrMsg = stringPtr(fmt.Sprintf("commit_failed: %v", err))
		outcome.CommitErr = err
		return outcome
	}
	return outcome
}

// commitOutcome records the items, the terminal status and the counters.
func (r *Registry) commitOutcome(job repository.Job, taskID int64, result jobs.Result, outcome RunOutcome, normalRun bool) error {
	// Items first, then the terminal status: if the item write fails, the task must
	// still be "running" so the next start repairs it. Writing the status first would
	// leave a task that claims success with no items behind it.
	//
	// Upsert, not insert: the runner already reported (and therefore persisted) every
	// item it delivered through Ticket.Report. Re-inserting would duplicate each row.
	if err := r.store.UpsertTaskItems(taskItemRows(taskID, result.Items)); err != nil {
		return err
	}
	if result.SourceScanComplete && outcome.Status == repository.TaskStatusSuccess {
		if err := r.store.SaveSourceView(job, result.SourceEntries, true, result.FullScan, r.clock.Now().Unix()); err != nil {
			msg := err.Error()
			if setErr := r.store.SetTaskStatus(taskID, repository.TaskStatusFailed, &msg, nil); setErr != nil {
				return errors.Join(err, setErr)
			}
			return err
		}
	}
	finished := r.clock.Now().Unix()
	var terminalErr error
	if normalRun {
		_, terminalErr = r.store.FinishAndEnqueueTask(taskID, outcome.Status, outcome.ErrMsg, finished)
	} else {
		terminalErr = r.store.SetTaskStatus(taskID, outcome.Status, outcome.ErrMsg, nil)
	}
	if err := terminalErr; err != nil {
		return err
	}
	counts, err := r.store.TaskItemCounts(taskID)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"waitNum":    counts["waitNum"],
		"runningNum": counts["runningNum"],
		"successNum": counts["successNum"],
		"failNum":    counts["failNum"],
		"otherNum":   counts["otherNum"],
		"allNum":     counts["allNum"],
		"endTime":    finished,
		"duration":   int64(0),
	}
	if task, err := r.store.TaskByID(taskID); err == nil && task.RunTime != nil {
		payload["duration"] = finished - *task.RunTime
	}
	if sum, err := r.store.TaskSuccessBytes(taskID); err == nil {
		payload["sumSize"] = sum
	}
	if err := r.store.StoreTaskNum(taskID, payload); err != nil {
		return err
	}
	if normalRun && r.completed != nil {
		r.completed(job, outcome, counts, payload)
	}
	return nil
}

func stringPtr(value string) *string { return &value }

// itemRow converts one run item into a job_task_item insert payload.
func itemRow(item jobs.Item, taskID int64) map[string]any {
	return map[string]any{
		"taskId":         taskID,
		"srcPath":        item.SrcPath,
		"dstPath":        item.DstPath,
		"isPath":         item.IsPath,
		"fileName":       item.FileName,
		"fileSize":       item.FileSize,
		"type":           item.Type,
		"openlistTaskId": item.OpenListTaskID,
		"status":         item.Status,
		"errMsg":         item.ErrMsg,
		"retryReason":    item.RetryReason,
		"rapidUpload":    item.RapidUpload,
	}
}

func taskItemRows(taskID int64, items []jobs.Item) []map[string]any {
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		rows = append(rows, itemRow(item, taskID))
	}
	return rows
}

// DispatchDue delivers linked jobs whose delay expired (jobLinks.dispatchDue).
// The claim and the result are separate transactions, and the target run happens
// between them, so a slow target never holds a database write transaction.
func (r *Registry) DispatchDue() int {
	due, err := r.store.DueDispatches(r.clock.Now().Unix())
	if err != nil {
		r.logger.Printf("link dispatch failed: %v", err)
		return 0
	}
	dispatched := 0
	for _, row := range due {
		dispatchID := asInt64(row["id"])
		target := asInt64(row["target"])
		claimed, err := r.store.ClaimDispatch(dispatchID, r.clock.Now().Unix())
		if err != nil {
			r.logger.Printf("link dispatch claim failed: %v", err)
			continue
		}
		if !claimed {
			continue
		}
		result, detail := r.LaunchLinked(target)
		if err := r.store.SetDispatchResult(dispatchID, result, detail); err != nil {
			r.logger.Printf("link result failed: %v", err)
		}
		dispatched++
	}
	return dispatched
}

// LinkOutcome is the frozen dispatch result word plus its optional reason key.
type LinkOutcome struct {
	Result string
	Detail *string
}

// DispatchResult words used by job_dispatch.result.
const (
	LinkExecuted = "executed"
	LinkSkipped  = "skipped"
	LinkFailed   = "failed"
)

// LaunchLinked starts a target job for a link delivery.
func (r *Registry) LaunchLinked(jobID int64) (string, *string) {
	outcome := r.LaunchLinkedOutcome(jobID)
	return outcome.Result, outcome.Detail
}

// LaunchLinkedOutcome reports the frozen words and reasons.
func (r *Registry) LaunchLinkedOutcome(jobID int64) LinkOutcome {
	status, ok := r.Status(jobID)
	if !ok {
		return LinkOutcome{Result: LinkFailed, Detail: stringPtr("link_target_disabled")}
	}
	if job := status.Snapshot(); job.Enable != 1 || status.Removed() {
		return LinkOutcome{Result: LinkFailed, Detail: stringPtr("link_target_disabled")}
	}
	admission, admitted := r.Admit(jobID)
	switch admission {
	case Busy:
		return LinkOutcome{Result: LinkSkipped}
	case Updating:
		return LinkOutcome{Result: LinkFailed, Detail: stringPtr("link_updating")}
	}
	if admitted == nil {
		return LinkOutcome{Result: LinkFailed, Detail: stringPtr("link_start_failed")}
	}
	defer r.Release(jobID)
	if _, err := r.StartRun(context.Background(), jobID, admitted.Snapshot()); err != nil {
		r.logger.Printf("link target %d could not start: %v", jobID, err)
		return LinkOutcome{Result: LinkFailed, Detail: stringPtr("link_start_failed")}
	}
	return LinkOutcome{Result: LinkExecuted}
}

// asInt64 narrows a SQLite value.
func asInt64(value any) int64 {
	switch v := value.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	}
	return 0
}

// DescribeOutcome renders one run outcome for logs.
func DescribeOutcome(o jobs.Outcome) string {
	state := "success"
	switch o.Status {
	case repository.TaskStatusPartial:
		state = "partial"
	case repository.TaskStatusFailed:
		state = "failed"
	case repository.TaskStatusTimeout:
		state = "timeout"
	case repository.TaskStatusManual:
		state = "aborted"
	case repository.TaskStatusAborted:
		state = "interrupted"
	}
	return fmt.Sprintf("task %d %s (%d items)", o.TaskID, state, len(o.Items))
}
