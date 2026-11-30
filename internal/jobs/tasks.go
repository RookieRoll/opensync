package jobs

import (
	"encoding/json"

	"taosync/internal/repository"
)

// Tasks is the task history use-case layer (service/syncJob/taskService.py).
type Tasks struct {
	Store    *repository.Store
	Registry Scheduler
}

// NewTasks returns the task service.
func NewTasks(store *repository.Store, registry Scheduler) *Tasks {
	return &Tasks{Store: store, Registry: registry}
}

// List returns one page of a job's task history with the frozen counters and file
// statistics folded in.
func (t *Tasks) List(params map[string]any) (any, error) {
	query := map[string]any{}
	for key, value := range params {
		query[key] = value
	}
	jobID, ok := asJobID(query["id"])
	if !ok {
		return nil, repository.ErrJobNotFound
	}
	delete(query, "id")
	for _, key := range []string{"pageSize", "pageNum"} {
		if value, ok := query[key]; ok {
			if parsed, ok := asNumeric(value); ok {
				query[key] = parsed
			}
		}
	}
	rows, count, err := t.Store.Tasks(jobID, query)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	completed := make([]int64, 0, len(rows))
	for _, row := range rows {
		if asInt64(row["status"]) > repository.TaskStatusRunning {
			completed = append(completed, asInt64(row["id"]))
		}
	}
	stats, err := t.Store.TaskFileStats(completed)
	if err != nil {
		return nil, err
	}
	fileStats := map[int64]map[string]any{}
	for _, row := range stats {
		taskID := asInt64(row["taskId"])
		if fileStats[taskID] == nil {
			fileStats[taskID] = map[string]any{}
		}
		operation, _ := row["operation"].(string)
		fileStats[taskID][operation] = map[string]any{
			"count": asInt64(row["num"]),
			"size":  asInt64(row["bytes"]),
		}
	}
	// Older rows may lack the serialized counters; recompute them once so a list read
	// does not stay stale forever.
	backfill := map[int64]string{}
	for _, row := range rows {
		RenderReason(row)
		taskID := asInt64(row["id"])
		var taskNum map[string]any
		if raw, ok := row["taskNum"].(string); ok && raw != "" {
			_ = json.Unmarshal([]byte(raw), &taskNum)
		}
		if taskNum == nil {
			counts, err := t.Store.TaskItemCounts(taskID)
			if err != nil {
				return nil, err
			}
			taskNum = map[string]any{}
			for key, value := range counts {
				taskNum[key] = value
			}
			if asInt64(row["status"]) > repository.TaskStatusRunning {
				if payload, err := repository.MarshalTaskNum(taskNum); err == nil {
					backfill[taskID] = payload
				}
			}
		}
		for key, value := range taskNum {
			row[key] = value
		}
		if stats, ok := fileStats[taskID]; ok {
			row["fileStats"] = stats
			start := row["runTime"]
			if start == nil {
				start = row["createTime"]
			}
			if start != nil {
				startAt := asInt64(start)
				switch {
				case row["endTime"] == nil && row["duration"] != nil:
					row["endTime"] = startAt + asInt64(row["duration"])
				case row["duration"] == nil && row["endTime"] != nil:
					duration := asInt64(row["endTime"]) - startAt
					if duration < 0 {
						duration = 0
					}
					row["duration"] = duration
				}
			}
		}
	}
	// The backfill is a small, best-effort write; a failure must not fail the read.
	_ = t.Store.SetTaskNums(backfill)
	if _, paged := query["pageSize"]; paged {
		if _, alsoPaged := query["pageNum"]; alsoPaged {
			return map[string]any{"dataList": rows, "count": count}, nil
		}
	}
	return rows, nil
}

// Details returns one page of task items with the retried-run information attached
// (jobService.getTaskDetails).
func (t *Tasks) Details(params map[string]any) (any, error) {
	query := map[string]any{}
	for key, value := range params {
		query[key] = value
	}
	for _, key := range []string{"taskId", "status", "type", "rapidUpload", "pageSize", "pageNum"} {
		if value, ok := query[key]; ok {
			if parsed, ok := asNumeric(value); ok {
				query[key] = parsed
			}
		}
	}
	result, count, err := t.Store.TaskItems(query)
	if err != nil {
		return nil, err
	}
	if result == nil {
		result = []map[string]any{}
	}
	for _, row := range result {
		RenderReason(row)
	}
	retryIDs := make([]int64, 0, len(result))
	for _, row := range result {
		if id, ok := row["retryTaskId"].(int64); ok && id != 0 {
			retryIDs = append(retryIDs, id)
		}
	}
	if len(retryIDs) > 0 {
		runs, err := t.Store.FileRetryResults(retryIDs)
		if err != nil {
			return nil, err
		}
		byID := map[int64]map[string]any{}
		for _, run := range runs {
			byID[asInt64(run["id"])] = run
		}
		for _, row := range result {
			retryID, ok := row["retryTaskId"].(int64)
			if !ok {
				continue
			}
			run, ok := byID[retryID]
			if !ok {
				continue
			}
			retry := map[string]any{}
			for key, value := range run {
				retry[key] = value
			}
			if row["lastRetryStatus"] != nil {
				retry["status"] = row["lastRetryStatus"]
				retry["errMsg"] = row["lastRetryError"]
				retry["retryReason"] = row["lastRetryReason"]
			} else if asInt64(run["status"]) < repository.TaskStatusSuccess {
				// A retry that is still running reports its live queue state below.
				if live, ok := t.liveRetry(retryID, asInt64(row["id"])); ok {
					for key, value := range live {
						retry[key] = value
					}
					retry["errMsg"] = nil
					retry["retryReason"] = nil
				}
			}
			row["retry"] = RenderReason(retry)
		}
	}
	if _, paged := query["pageSize"]; paged {
		if _, alsoPaged := query["pageNum"]; alsoPaged {
			return map[string]any{"dataList": result, "count": count}, nil
		}
	}
	return result, nil
}

// liveRetry reports the queue position of a retry that is still running. The retry
// body is a later slice, so this build reports nothing rather than a guess.
func (t *Tasks) liveRetry(retryID, itemID int64) (map[string]any, bool) { return nil, false }

// Remove deletes the items of a finished task (taskService.removeTask).
func (t *Tasks) Remove(taskID int64) error {
	if _, err := t.Store.TaskByID(taskID); err != nil {
		return err
	}
	return t.Store.DeleteTaskItemsOfTask(taskID)
}

// Counters returns the frozen counter set for one task.
func (t *Tasks) Counters(taskID int64) (map[string]int64, error) {
	return t.Store.TaskItemCounts(taskID)
}

// RetryRequest is one validated file-retry call.
type RetryRequest struct {
	TaskID int64
	ItemID *int64
}

// RetryFiles starts a file-level retry of the failed items of a task
// (jobService.retryFiles).
//
// The retry task body is a later slice: this claims the eligible items and creates
// the run row, then reports the frozen not-implemented error so the caller learns
// the claim happened but nothing was transferred. The run row is marked failed with
// that reason instead of staying "running", so no task can look stuck.
func (t *Tasks) RetryFiles(req RetryRequest) (map[string]any, error) {
	source, err := t.Store.TaskByID(req.TaskID)
	if err != nil {
		return nil, err
	}
	if t.Registry != nil {
		status, ok := t.Registry.Lookup(source.JobID)
		if !ok || status.Job().Enable != 1 {
			return nil, ErrDisabledJob
		}
	}
	retryID, items, err := t.Store.ClaimFileRetries(req.TaskID, source.JobID, req.ItemID, nil)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return map[string]any{"id": nil, "count": 0}, nil
	}
	reason := "sync_not_implemented"
	if retryID != nil {
		_ = t.Store.SetTaskStatus(*retryID, repository.TaskStatusFailed, &reason, nil)
	}
	result := map[string]any{"id": nil, "count": len(items), "notImplemented": true}
	if retryID != nil {
		result["id"] = *retryID
	}
	return result, ErrSyncNotImplemented
}
