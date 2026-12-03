package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"opensync/internal/cron"
	"opensync/internal/repository"
)

// Service is the job use-case layer. It owns the ordering rules of
// service/syncJob/jobService.py and delegates timing to the scheduler.
//
// Schedule edits serialize a short database update with run admission.
// No database transaction spans a file transfer.
type Service struct {
	Store    *repository.Store
	Registry Scheduler
}

// New returns a service bound to a store and a scheduler.
func New(store *repository.Store, registry Scheduler) *Service {
	return &Service{Store: store, Registry: registry}
}

// AddJob creates a job, registers it and persists it. A job that cannot be
// scheduled is rolled back and reported, matching jobClient.__init__'s cleanup.
func (s *Service) AddJob(input map[string]any) (map[string]any, error) {
	job, err := normaliseJob(input)
	if err != nil {
		return nil, err
	}
	id, err := s.Store.InsertJob(job)
	if err != nil {
		return nil, err
	}
	stored, err := s.Store.JobByID(id)
	if err != nil {
		return nil, err
	}
	if err := s.Registry.Register(stored); err != nil {
		// The frozen implementation deletes a job whose schedule cannot be built.
		_ = s.Store.DeleteJob(id)
		return nil, err
	}
	return s.jobPayload(stored)
}

// EditJob replaces a job and its trigger. It refuses while the job runs.
func (s *Service) EditJob(input map[string]any) (map[string]any, error) {
	id, ok := asJobID(input["id"])
	if !ok {
		return nil, repository.ErrJobNotFound
	}
	job, err := normaliseJob(input)
	if err != nil {
		return nil, err
	}
	stored, err := s.Registry.EditJob(id, func(previous repository.Job) (repository.Job, error) {
		if err := s.Store.UpdateJob(id, job, snapshotChanged(previous, job)); err != nil {
			return repository.Job{}, err
		}
		return s.Store.JobByID(id)
	})
	if err != nil {
		return nil, err
	}
	return s.jobPayload(stored)
}

// snapshotChanged reports whether a source-relevant column changed.
func snapshotChanged(previous repository.Job, next map[string]any) bool {
	before := previous.JobMap()
	for _, field := range repository.SourceSnapshotFields {
		if !sameValue(before[field], next[field]) {
			return true
		}
	}
	return false
}

// sameValue compares one source-snapshot column between the stored row and the
// incoming payload.
//
// The numeric comparison is only used when BOTH sides are numeric; comparing
// everything through asInt would map any non-numeric string (a source path, say) to
// 0 and report "/a" and "/b" as equal, which would silently skip clearing the source
// snapshot after a path change.
func sameValue(left, right any) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftNumber, leftIsNumber := asNumeric(left)
	rightNumber, rightIsNumber := asNumeric(right)
	if leftIsNumber && rightIsNumber {
		return leftNumber == rightNumber
	}
	return renderValue(left) == renderValue(right)
}

// SameValue exposes the column comparison for tests and callers that need the same
// rule (numeric only when both sides are numeric, otherwise text).
func SameValue(left, right any) bool { return sameValue(left, right) }

// renderValue renders a payload value for text comparison. Non-string values use
// their numeric form, so an int64 5 and a JSON float64 5 already compare equal above.
func renderValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if number, ok := asNumeric(value); ok {
		return fmt.Sprint(number)
	}
	return fmt.Sprint(value)
}

// normaliseJob validates the payload and renders it as job columns.
func normaliseJob(input map[string]any) (map[string]any, error) {
	job := map[string]any{}
	for key, value := range input {
		// Handler-injected fields are not job columns.
		if key == "__user" || key == "__lang" || key == "id" {
			continue
		}
		job[key] = value
	}
	// Numeric columns carry the schema defaults rather than NULL, so the stored row looks
	// the same whether the client sent the field or omitted it.
	for key, value := range map[string]int64{
		"enable": 1, "method": 0, "isCron": 0, "sourceMode": 0,
		"useCacheT": 0, "scanIntervalT": 0, "useCacheS": 0, "scanIntervalS": 0,
	} {
		if _, ok := job[key]; !ok || job[key] == nil {
			job[key] = value
		}
	}
	if _, ok := job["interval"]; !ok {
		job["interval"] = nil
	}
	if err := CleanJobInput(job, nil); err != nil {
		return nil, err
	}
	// Columns without a value are stored as NULL rather than as Go zero values.
	for _, key := range []string{"remark", "alistId", "interval", "year", "month", "day", "week",
		"day_of_week", "hour", "minute", "second", "start_date", "end_date", "exclude",
		"minFileSize", "maxFileSize", "groupId"} {
		if _, ok := job[key]; !ok {
			job[key] = nil
		}
	}
	if asInt(job["isCron"]) == 0 && asInt(job["interval"]) <= 0 {
		return nil, validationError("interval_lost")
	}
	if asInt(job["isCron"]) == 1 {
		if _, err := cron.Compile(cron.FromValues(job), time.Local); err != nil {
			return nil, err
		}
	}
	return job, nil
}

// jobPayload renders one stored job the way the frozen API returns it.
func (s *Service) jobPayload(job repository.Job) (map[string]any, error) {
	stored, err := s.Store.JobByID(job.ID)
	if err != nil {
		return nil, err
	}
	return stored.JobMap(), nil
}

// DeleteJob removes a job and forgets its schedule.
func (s *Service) DeleteJob(jobID int64) error {
	s.Registry.Unregister(jobID)
	return s.Store.DeleteJob(jobID)
}

// PauseJob disables a scheduled job; a manual-only job cannot be disabled.
func (s *Service) PauseJob(jobID int64) error {
	if err := s.Registry.Pause(jobID); err != nil {
		return err
	}
	if err := s.Store.SetJobEnable(jobID, 0); err != nil {
		return err
	}
	return s.Store.AbortUnfinishedTasksOfJob(jobID)
}

// ContinueJob enables a paused job.
func (s *Service) ContinueJob(jobID int64) error {
	if err := s.Registry.Resume(jobID); err != nil {
		return err
	}
	return s.Store.SetJobEnable(jobID, 1)
}

// PauseAll pauses every scheduled job of a group (nil means all groups).
func (s *Service) PauseAll(groupFilter any) error {
	list, err := s.enabledJobs(groupFilter)
	if err != nil {
		return err
	}
	for _, job := range list {
		if job.IsCron == 2 || job.Enable != 1 {
			continue
		}
		if err := s.PauseJob(job.ID); err != nil {
			return err
		}
	}
	return nil
}

// ContinueAll enables every paused scheduled job of a group.
func (s *Service) ContinueAll(groupFilter any) error {
	list, err := s.allJobs(groupFilter)
	if err != nil {
		return err
	}
	for _, job := range list {
		if job.IsCron == 2 || job.Enable == 1 {
			continue
		}
		if err := s.ContinueJob(job.ID); err != nil {
			return err
		}
	}
	return nil
}

// AbortJob cancels the run in progress, if any.
func (s *Service) AbortJob(jobID int64) error {
	if _, ok := s.Registry.Lookup(jobID); !ok {
		return repository.ErrJobNotFound
	}
	s.Registry.Abort(jobID)
	return nil
}

// RunJob starts one job manually (jobService.doJobManual).
func (s *Service) RunJob(ctx context.Context, jobID int64) (Outcome, error) {
	status, ok := s.Registry.Lookup(jobID)
	if !ok {
		return Outcome{}, repository.ErrJobNotFound
	}
	if status.Job().Enable != 1 {
		return Outcome{}, ErrDisabledJob
	}
	return s.Registry.Trigger(ctx, jobID)
}

// RunAll starts every enabled job of a group (jobService.doAllJobManual).
func (s *Service) RunAll(ctx context.Context, groupFilter any) ([]Outcome, error) {
	list, err := s.enabledJobs(groupFilter)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNoJobForRun
	}
	outcomes := make([]Outcome, 0, len(list))
	for _, job := range list {
		outcome, err := s.RunJob(ctx, job.ID)
		if err != nil {
			// The frozen loop skips a job that is already running instead of failing
			// the whole request, so a manual "run all" can still start the rest.
			if errors.Is(err, ErrJobRunning) {
				continue
			}
			return outcomes, err
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes, nil
}

func (s *Service) enabledJobs(groupFilter any) ([]repository.Job, error) {
	filter, err := NormalizeGroupFilter(groupFilter)
	if err != nil {
		return nil, err
	}
	return s.Store.EnabledJobs(filter)
}

func (s *Service) allJobs(groupFilter any) ([]repository.Job, error) {
	filter, err := NormalizeGroupFilter(groupFilter)
	if err != nil {
		return nil, err
	}
	if filter == nil {
		return s.Store.AllJobs()
	}
	if text, ok := filter.(string); ok && text == "ungrouped" {
		return s.Store.JobsByGroup(nil)
	}
	id := filter.(int64)
	return s.Store.JobsByGroup(&id)
}

// List returns the job list with group names and the newest task summary, using
// the frozen pagination semantics.
func (s *Service) List(params map[string]any) (any, error) {
	query := map[string]any{}
	for key, value := range params {
		query[key] = value
	}
	if _, ok := query["groupId"]; ok {
		filter, err := NormalizeGroupFilter(query["groupId"])
		if err != nil {
			return nil, err
		}
		if filter == nil {
			delete(query, "groupId")
		} else {
			query["groupId"] = filter
		}
	}
	for _, key := range []string{"pageSize", "pageNum"} {
		if value, ok := query[key]; ok {
			if parsed, ok := asNumeric(value); ok {
				query[key] = parsed
			}
		}
	}
	rows, count, err := s.Store.Jobs(query)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	groupIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, asInt64(row["id"]))
		if groupID, ok := row["groupId"].(int64); ok {
			groupIDs = append(groupIDs, groupID)
		}
	}
	names, err := s.Store.GroupNames(groupIDs)
	if err != nil {
		return nil, err
	}
	latest, err := s.Store.LatestTasks(ids)
	if err != nil {
		return nil, err
	}
	byJob := map[int64]map[string]any{}
	for _, task := range latest {
		byJob[asInt64(task["jobId"])] = task
	}
	for _, row := range rows {
		jobID := asInt64(row["id"])
		if groupID, ok := row["groupId"].(int64); ok {
			row["groupName"] = names[groupID]
		} else {
			row["groupName"] = nil
		}
		task, ok := byJob[jobID]
		if !ok {
			row["lastTask"] = nil
			continue
		}
		row["lastTask"] = summariseTask(task)
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	if _, paged := query["pageSize"]; paged {
		if _, alsoPaged := query["pageNum"]; alsoPaged {
			return map[string]any{"dataList": rows, "count": count}, nil
		}
	}
	return rows, nil
}

// summariseTask folds the item counters into the lastTask payload.
func summariseTask(task map[string]any) map[string]any {
	taskNum := map[string]any{}
	if raw, ok := task["taskNum"].(string); ok && raw != "" {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			taskNum = parsed
		}
	}
	pick := func(key, fallback string) any {
		if value, ok := taskNum[key]; ok {
			return value
		}
		return task[fallback]
	}
	task["allNum"] = defaultInt(pick("allNum", "itemAllNum"))
	task["successNum"] = defaultInt(pick("successNum", "itemSuccessNum"))
	task["failNum"] = defaultInt(pick("failNum", "itemFailNum"))
	task["otherNum"] = defaultInt(pick("otherNum", "itemOtherNum"))
	if value, ok := taskNum["duration"]; ok {
		task["duration"] = value
	} else {
		task["duration"] = nil
	}
	for _, key := range []string{"taskNum", "itemAllNum", "itemSuccessNum", "itemFailNum", "itemOtherNum"} {
		delete(task, key)
	}
	return RenderReason(task)
}

func defaultInt(value any) int64 {
	if value == nil {
		return 0
	}
	return asInt64(value)
}

// Current returns the active task summary or its items for one status tab.
func (s *Service) Current(jobID int64, filter *int64, languages ...string) (any, error) {
	status, ok := s.Registry.Lookup(jobID)
	if !ok {
		return nil, repository.ErrJobNotFound
	}
	if !status.Running() {
		return nil, nil
	}
	taskID, ok := status.RunningTaskID()
	if !ok {
		return nil, nil
	}
	queuedRetries := s.Registry.QueuedRetries(jobID, taskID)
	active := status.ActiveItems(taskID)
	items, _, err := s.Store.TaskItems(map[string]any{"taskId": taskID})
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		RenderReason(item, languages...)
	}
	if len(active) > 0 || len(queuedRetries) > 0 {
		seen := make(map[ItemKey]bool, len(items))
		for _, row := range items {
			src, _ := row["srcPath"].(string)
			dst, _ := row["dstPath"].(string)
			name, _ := row["fileName"].(string)
			seen[ItemKey{src, dst, name, asInt64(row["type"])}] = true
		}
		sort.Slice(active, func(i, j int) bool {
			a, b := active[i], active[j]
			if a.SrcPath != b.SrcPath {
				return a.SrcPath < b.SrcPath
			}
			if a.DstPath != b.DstPath {
				return a.DstPath < b.DstPath
			}
			return a.FileName < b.FileName
		})
		for _, item := range active {
			if seen[item.Key()] {
				continue
			}
			row := map[string]any{"taskId": taskID, "srcPath": item.SrcPath, "dstPath": item.DstPath, "fileName": item.FileName, "type": item.Type, "status": item.Status, "isPath": item.IsPath, "alistTaskId": item.AlistTaskID, "progress": item.Progress}
			if item.FileSize != nil {
				row["fileSize"] = *item.FileSize
			}
			items = append(items, row)
			seen[item.Key()] = true
		}
		for _, row := range queuedRetries {
			src, _ := row["srcPath"].(string)
			dst, _ := row["dstPath"].(string)
			name, _ := row["fileName"].(string)
			if !seen[ItemKey{src, dst, name, asInt64(row["type"])}] {
				items = append(items, row)
			}
		}
	}
	if filter != nil {
		return currentStatusItems(items, *filter), nil
	}
	task, err := s.Store.TaskByID(taskID)
	if err != nil {
		return nil, err
	}
	summary := currentSummary(task, items)
	scanFinished, fileRetry, firstSync := status.RunFlags(taskID)
	summary["scanFinish"], summary["fileRetry"] = scanFinished, fileRetry
	summary["firstSync"] = nil
	summary["syncDuration"] = int64(0)
	if firstSync != 0 {
		summary["firstSync"] = firstSync
		summary["syncDuration"] = max(int64(0), time.Now().Unix()-firstSync)
	}
	return summary, nil
}

func currentSummary(task repository.TaskRow, items []map[string]any) map[string]any {
	byStatus := map[string][]map[string]any{
		"wait":    []map[string]any{},
		"running": []map[string]any{},
		"success": []map[string]any{},
		"fail":    []map[string]any{},
		"other":   []map[string]any{},
	}
	buckets := map[int64]string{
		repository.ItemStatusWaiting: "wait",
		repository.ItemStatusRunning: "running",
		repository.ItemStatusSuccess: "success",
		repository.ItemStatusFailed:  "fail",
	}
	sizes := map[string]int64{"wait": 0, "running": 0, "success": 0, "fail": 0, "other": 0}
	counts := map[string]int{"wait": 0, "running": 0, "success": 0, "fail": 0, "other": 0}
	var rapidBytes int64
	for _, item := range items {
		bucket := buckets[asInt64(item["status"])]
		if bucket == "" {
			bucket = "other"
		}
		if bucket == "success" && asInt64(item["rapidUpload"]) != 0 {
			rapidBytes += asInt64(item["fileSize"])
		}
		byStatus[bucket] = append(byStatus[bucket], item)
		counts[bucket]++
		if asInt64(item["type"]) != 1 {
			sizes[bucket] += asInt64(item["fileSize"])
		}
	}
	return map[string]any{
		"taskId":           task.ID,
		"tasks":            byStatus,
		"num":              counts,
		"size":             sizes,
		"doingTask":        byStatus["running"],
		"rapidUploadBytes": rapidBytes,
		"createTime":       task.CreateTime,
		"duration":         max(int64(0), time.Now().Unix()-task.CreateTime),
	}
}

func currentStatusItems(items []map[string]any, status int64) []map[string]any {
	filtered := make([]map[string]any, 0)
	for _, item := range items {
		value := asInt64(item["status"])
		if value == status || (status == -1 && value >= 3 && value <= 9 && value != repository.ItemStatusFailed) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}
