package jobs

import (
	"encoding/json"

	"opensync/internal/repository"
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
func (t *Tasks) List(params map[string]any, languages ...string) (any, error) {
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
		RenderReason(row, languages...)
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
		row["canDelete"] = asInt64(row["canDelete"]) != 0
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
func (t *Tasks) Details(params map[string]any, languages ...string) (any, error) {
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
	if err := t.renderTaskItems(result, languages...); err != nil {
		return nil, err
	}
	if _, paged := query["pageSize"]; paged {
		if _, alsoPaged := query["pageNum"]; alsoPaged {
			return map[string]any{"dataList": result, "count": count}, nil
		}
	}
	return result, nil
}

// renderTaskItems runs after live-page locks have been released because retry
// decoration may query the registry again.
func (t *Tasks) renderTaskItems(result []map[string]any, languages ...string) error {
	for _, row := range result {
		RenderReason(row, languages...)
	}
	retryIDs := make([]int64, 0, len(result))
	for _, row := range result {
		if id, ok := row["retryTaskId"].(int64); ok && id != 0 {
			retryIDs = append(retryIDs, id)
		}
	}
	runs, err := t.Store.FileRetryResults(retryIDs)
	if err != nil {
		return err
	}
	byID := make(map[int64]map[string]any, len(runs))
	for _, run := range runs {
		byID[asInt64(run["id"])] = run
	}
	for _, row := range result {
		retryID, _ := row["retryTaskId"].(int64)
		run := byID[retryID]
		if run == nil && row["lastRetryStatus"] == nil {
			continue
		}
		retry := make(map[string]any, len(run))
		for key, value := range run {
			retry[key] = value
		}
		if row["lastRetryStatus"] != nil {
			retry["status"] = row["lastRetryStatus"]
			retry["errMsg"] = row["lastRetryError"]
			retry["retryReason"] = row["lastRetryReason"]
		} else if asInt64(run["status"]) < repository.TaskStatusSuccess {
			if live, ok := t.Registry.LiveRetry(retryID, asInt64(row["id"])); ok {
				for key, value := range live {
					retry[key] = value
				}
				retry["errMsg"] = nil
				retry["retryReason"] = nil
			}
		}
		row["retry"] = RenderReason(retry, languages...)
	}
	return nil
}

// Remove deletes the items of a finished task (taskService.removeTask).
func (t *Tasks) Remove(taskID int64) error {
	task, err := t.Store.TaskByID(taskID)
	if err != nil {
		return err
	}
	return t.Registry.ReadTaskItems(task.JobID, taskID, func(_ map[ItemKey]Item, _ []map[string]any, live bool) error {
		if live {
			return repository.ErrTaskRunning
		}
		return t.Store.DeleteTaskRecord(taskID)
	})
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
func (t *Tasks) RetryFiles(req RetryRequest) (map[string]any, error) {
	source, err := t.Store.TaskByID(req.TaskID)
	if err != nil {
		return nil, err
	}
	return t.Registry.RetryFiles(source.JobID, req)
}
