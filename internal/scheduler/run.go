package scheduler

import (
	"context"
	"errors"
	"fmt"

	"taosync/internal/jobs"
	"taosync/internal/repository"
)

// RunOutcome is the terminal decision for one task. It is the same value the job
// use cases see, so there is exactly one outcome type across the boundary.
type RunOutcome = jobs.Outcome

// Trigger admits one run of a job, executes it synchronously and releases the
// slot. It is the only entry point that starts a run, so the per-job lock and the
// global quota can never be bypassed.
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

// StartRun executes one run for an already admitted job.
func (r *Registry) StartRun(ctx context.Context, jobID int64, job repository.Job) (RunOutcome, error) {
	if job.Enable != 1 {
		return RunOutcome{}, ErrDisabledJob
	}
	taskID, err := r.store.InsertTask(jobID, r.clock.Now().Unix(), repository.TaskStatusRunning, 0)
	if err != nil {
		return RunOutcome{}, err
	}
	return r.execute(ctx, job, taskID), nil
}

// execute performs one run and commits its terminal transition.
func (r *Registry) execute(parent context.Context, job repository.Job, taskID int64) RunOutcome {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if r.timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, r.timeout)
		defer cancel()
	}
	r.TrackRun(job.ID, taskID, cancel)
	defer r.FinishRun(job.ID)

	ticket := jobs.Ticket{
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
			// than the file in flight. No transaction spans the transfer itself.
			return r.store.InsertTaskItems([]map[string]any{itemRow(item, taskID)})
		},
	}

	result, runErr := r.runner.Run(ctx, ticket)

	outcome := RunOutcome{TaskID: taskID, Items: result.Items}
	cancelled := errors.Is(ctx.Err(), context.Canceled)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	switch {
	case timedOut:
		outcome.Status = repository.TaskStatusTimeout
		outcome.TimedOut = true
		outcome.ErrMsg = stringPtr("task_timeout")
	case cancelled:
		outcome.Status = repository.TaskStatusManual
		outcome.Aborted = true
		outcome.ErrMsg = stringPtr("copy_interrupted")
	case runErr != nil:
		outcome.Status = repository.TaskStatusFailed
		outcome.ErrMsg = stringPtr(runErr.Error())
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

	if err := r.commitOutcome(taskID, result, outcome); err != nil {
		r.logger.Printf("job %d task %d could not be committed: %v", job.ID, taskID, err)
		if outcome.ErrMsg == nil {
			outcome.ErrMsg = stringPtr(err.Error())
		}
	}
	return outcome
}

// commitOutcome records the items, the terminal status and the counters.
func (r *Registry) commitOutcome(taskID int64, result jobs.Result, outcome RunOutcome) error {
	if err := r.store.InsertTaskItems(taskItemRows(taskID, result.Items)); err != nil {
		return err
	}
	if err := r.store.SetTaskStatus(taskID, outcome.Status, outcome.ErrMsg, nil); err != nil {
		return err
	}
	counts, err := r.store.TaskItemCounts(taskID)
	if err != nil {
		return err
	}
	finished := r.clock.Now().Unix()
	payload := map[string]any{
		"waitNum":    counts["waitNum"],
		"runningNum": counts["runningNum"],
		"successNum": counts["successNum"],
		"failNum":    counts["failNum"],
		"otherNum":   counts["otherNum"],
		"allNum":     counts["allNum"],
		"endTime":    finished,
	}
	if task, err := r.store.TaskByID(taskID); err == nil && task.RunTime != nil {
		payload["duration"] = finished - *task.RunTime
	}
	if sum, err := r.store.TaskSuccessBytes(taskID); err == nil {
		payload["sumSize"] = sum
	}
	return r.store.StoreTaskNum(taskID, payload)
}

func stringPtr(value string) *string { return &value }

// itemRow converts one run item into a job_task_item insert payload.
func itemRow(item jobs.Item, taskID int64) map[string]any {
	return map[string]any{
		"taskId":      taskID,
		"srcPath":     item.SrcPath,
		"dstPath":     item.DstPath,
		"isPath":      item.IsPath,
		"fileName":    item.FileName,
		"fileSize":    item.FileSize,
		"type":        item.Type,
		"alistTaskId": item.AlistTaskID,
		"status":      item.Status,
		"errMsg":      item.ErrMsg,
		"retryReason": nil,
		"rapidUpload": item.RapidUpload,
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
