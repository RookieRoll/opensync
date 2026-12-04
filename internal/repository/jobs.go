package repository

// Job, group, link and task rows: the SQL half of mapper/jobMapper.py,
// mapper/jobGroupMapper.py and mapper/jobLinkMapper.py.
//
// Read/write access to one table never spans a transaction that also waits on the
// network: these helpers only touch SQLite, and callers hand them plain values.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Task statuses from mapper/jobMapper.py and common/locales.py task_status.
const (
	TaskStatusWaiting = 0
	TaskStatusRunning = 1
	TaskStatusSuccess = 2
	TaskStatusPartial = 3
	TaskStatusAborted = 4 // aborted because the process restarted
	TaskStatusTimeout = 5
	TaskStatusFailed  = 6
	TaskStatusManual  = 7 // failed items / aborted by hand
	TaskStatusNothing = 8 // no files needed syncing
)

// Item statuses for job_task_item. Only 0, 2 and 7 apply to deletion items.
const (
	ItemStatusWaiting   = 0
	ItemStatusRunning   = 1
	ItemStatusSuccess   = 2
	ItemStatusCanceling = 3
	ItemStatusCanceled  = 4
	ItemStatusError     = 5
	ItemStatusFailing   = 6
	ItemStatusFailed    = 7
	ItemStatusWaitRetry = 8
	ItemStatusRetrying  = 9
)

// Operation types for job_task_item.type.
const (
	OperationCopy   = 0
	OperationDelete = 1
	OperationMove   = 2
)

// SourceSnapshotFields are the job columns whose change invalidates the recorded
// source snapshot (jobMapper.SOURCE_SNAPSHOT_FIELDS).
var SourceSnapshotFields = []string{"openlistId", "srcPath", "dstPath", "method", "exclude", "minFileSize", "maxFileSize"}

// MaxSQLiteInteger bounds the file size filters, as jobService.normalizeFileSize does.
const MaxSQLiteInteger = 9223372036854775807

// Sentinel errors mirroring the frozen locale keys used across the job domain.
var (
	ErrJobNotFound     = errors.New("job_not_found")
	ErrTaskNotFound    = errors.New("task_not_found")
	ErrTaskRunning     = errors.New("task_running_cannot_delete")
	ErrGroupNotFound   = errors.New("job_group_not_found")
	ErrGroupNameExists = errors.New("job_group_name_exists")
	ErrGroupJobMissing = errors.New("job_group_job_missing")
	ErrSameExists      = errors.New("same_exists")
	ErrLinkJobMissing  = errors.New("link_job_missing")
	ErrLinkCycle       = errors.New("link_cycle")
	ErrLinkNotFound    = errors.New("link_not_found")
	// ErrJobChangedDuringSync is raised when the source-relevant columns changed
	// while a scan was running, so its result must not be committed.
	ErrJobChangedDuringSync = errors.New("job_changed_during_sync")
)

// Job is one job row. Column names keep the frozen camelCase keys so the HTTP
// payload is byte-compatible with the Vue client.
type Job struct {
	ID            int64
	Enable        int64
	Remark        *string
	SrcPath       string
	DstPath       string
	OpenListID    *int64
	UseCacheT     int64
	ScanIntervalT int64
	UseCacheS     int64
	ScanIntervalS int64
	Method        int64
	SourceMode    int64
	Interval      *int64
	IsCron        int64
	Year          *string
	Month         *string
	Day           *string
	Week          *string
	DayOfWeek     *string
	Hour          *string
	Minute        *string
	Second        *string
	StartDate     *string
	EndDate       *string
	Exclude       *string
	MinFileSize   *int64
	MaxFileSize   *int64
	GroupID       *int64
	CreateTime    int64
}

// JobMap renders the row the way the frozen mappers return dicts.
func (j Job) JobMap() map[string]any {
	row := map[string]any{
		"id":            j.ID,
		"enable":        j.Enable,
		"remark":        nullable(j.Remark),
		"srcPath":       j.SrcPath,
		"dstPath":       j.DstPath,
		"openlistId":    nullableInt(j.OpenListID),
		"useCacheT":     j.UseCacheT,
		"scanIntervalT": j.ScanIntervalT,
		"useCacheS":     j.UseCacheS,
		"scanIntervalS": j.ScanIntervalS,
		"method":        j.Method,
		"sourceMode":    j.SourceMode,
		"interval":      nullableInt(j.Interval),
		"isCron":        j.IsCron,
		"year":          nullable(j.Year),
		"month":         nullable(j.Month),
		"day":           nullable(j.Day),
		"week":          nullable(j.Week),
		"day_of_week":   nullable(j.DayOfWeek),
		"hour":          nullable(j.Hour),
		"minute":        nullable(j.Minute),
		"second":        nullable(j.Second),
		"start_date":    nullable(j.StartDate),
		"end_date":      nullable(j.EndDate),
		"exclude":       nullable(j.Exclude),
		"minFileSize":   nullableInt(j.MinFileSize),
		"maxFileSize":   nullableInt(j.MaxFileSize),
		"groupId":       nullableInt(j.GroupID),
		"createTime":    j.CreateTime,
	}
	return row
}

func nullable(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullableInt(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

// jobColumns lists the columns in declaration order; every reader scans through it.
var jobColumns = []string{
	"id", "enable", "remark", "srcPath", "dstPath", "openlistId", "useCacheT", "scanIntervalT",
	"useCacheS", "scanIntervalS", "method", "sourceMode", "interval", "isCron", "year", "month",
	"day", "week", "day_of_week", "hour", "minute", "second", "start_date", "end_date",
	"exclude", "minFileSize", "maxFileSize", "groupId", "createTime",
}

// scanJob reads one job row from a *sql.Row-like scanner.
type rowScanner interface{ Scan(dest ...any) error }

func scanJob(scan rowScanner) (Job, error) {
	var (
		job        Job
		remark     sql.NullString
		openlistID sql.NullInt64
		useCacheT  sql.NullInt64
		scanT      sql.NullInt64
		useCacheS  sql.NullInt64
		scanS      sql.NullInt64
		interval   sql.NullInt64
		year       sql.NullString
		month      sql.NullString
		day        sql.NullString
		week       sql.NullString
		dayOfWeek  sql.NullString
		hour       sql.NullString
		minute     sql.NullString
		second     sql.NullString
		startDate  sql.NullString
		endDate    sql.NullString
		exclude    sql.NullString
		minSize    sql.NullInt64
		maxSize    sql.NullInt64
		groupID    sql.NullInt64
		createTime sql.NullInt64
	)
	if err := scan.Scan(&job.ID, &job.Enable, &remark, &job.SrcPath, &job.DstPath, &openlistID,
		&useCacheT, &scanT, &useCacheS, &scanS, &job.Method,
		&job.SourceMode, &interval, &job.IsCron, &year, &month, &day, &week, &dayOfWeek, &hour,
		&minute, &second, &startDate, &endDate, &exclude, &minSize, &maxSize, &groupID, &createTime); err != nil {
		return job, err
	}
	// The scan-cache columns are nullable in an upgraded database; a NULL reads as 0
	// (the same value the column default carries).
	if useCacheT.Valid {
		job.UseCacheT = useCacheT.Int64
	}
	if scanT.Valid {
		job.ScanIntervalT = scanT.Int64
	}
	if useCacheS.Valid {
		job.UseCacheS = useCacheS.Int64
	}
	if scanS.Valid {
		job.ScanIntervalS = scanS.Int64
	}
	job.Remark = stringPtr(remark)
	job.OpenListID = intPtr(openlistID)
	job.Interval = intPtr(interval)
	job.Year = stringPtr(year)
	job.Month = stringPtr(month)
	job.Day = stringPtr(day)
	job.Week = stringPtr(week)
	job.DayOfWeek = stringPtr(dayOfWeek)
	job.Hour = stringPtr(hour)
	job.Minute = stringPtr(minute)
	job.Second = stringPtr(second)
	job.StartDate = stringPtr(startDate)
	job.EndDate = stringPtr(endDate)
	job.Exclude = stringPtr(exclude)
	job.MinFileSize = intPtr(minSize)
	job.MaxFileSize = intPtr(maxSize)
	job.GroupID = intPtr(groupID)
	if createTime.Valid {
		job.CreateTime = createTime.Int64
	}
	return job, nil
}

func stringPtr(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	text := value.String
	return &text
}

func intPtr(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	number := value.Int64
	return &number
}

// Jobs lists jobs for the frozen getJobList query shapes.
func (s *Store) Jobs(params map[string]any) ([]map[string]any, int64, error) {
	where, args := jobListWhere(params, true)
	return s.pagedJobs("select * from job "+where+"order by createTime desc, id desc ", args, params)
}

func jobListWhere(params map[string]any, includeEnable bool) (string, []any) {
	clauses := []string{}
	args := []any{}
	if groupFilter, ok := params["groupId"]; ok && groupFilter != nil {
		switch value := groupFilter.(type) {
		case string:
			if value == "ungrouped" {
				clauses = append(clauses, "groupId is null")
			}
		default:
			clauses = append(clauses, "groupId = ?")
			args = append(args, groupFilter)
		}
	}
	if search, ok := params["search"].(string); ok && strings.TrimSpace(search) != "" {
		clauses = append(clauses, "instr(lower(coalesce(remark,'')),lower(?))>0")
		args = append(args, strings.TrimSpace(search))
	}
	if enabled, ok := parseIntParam(params, "enable"); includeEnable && ok {
		clauses = append(clauses, "enable=?")
		args = append(args, enabled)
	}
	if len(clauses) == 0 {
		return "", args
	}
	return "where " + strings.Join(clauses, " and ") + " ", args
}

func (s *Store) JobStatusCounts(params map[string]any) (map[string]int64, error) {
	where, args := jobListWhere(params, false)
	rows, err := s.QueryRows("select enable,count(*) as num from job "+where+"group by enable", args...)
	counts := map[string]int64{"all": 0, "enabled": 0, "disabled": 0}
	for _, row := range rows {
		num := asInt64(row["num"])
		counts["all"] += num
		if asInt64(row["enable"]) == 1 {
			counts["enabled"] += num
		} else {
			counts["disabled"] += num
		}
	}
	return counts, err
}

// pagedJobs applies sqlBase.fetchall_to_page semantics: pageNum and pageSize
// together produce {dataList,count}, otherwise a plain list.
func (s *Store) pagedJobs(query string, args []any, params map[string]any) ([]map[string]any, int64, error) {
	pageSize, hasPageSize := parseIntParam(params, "pageSize")
	pageNum, hasPageNum := parseIntParam(params, "pageNum")
	paged := hasPageSize && hasPageNum
	count := int64(0)
	if paged {
		countSQL := strings.Replace(query, "select *", "select count(id)", 1)
		if i := strings.Index(countSQL, " order by "); i >= 0 {
			countSQL = countSQL[:i]
		}
		value, err := s.Scalar(countSQL, args...)
		if err != nil {
			return nil, 0, err
		}
		count = asInt64(value)
		args = append(append([]any{}, args...), pageSize, (pageNum-1)*pageSize)
		query += "limit ? offset ?"
	}
	rows, err := s.QueryRows(query, args...)
	if err != nil {
		return nil, 0, err
	}
	return rows, count, nil
}

func parseIntParam(params map[string]any, key string) (int64, bool) {
	value, ok := params[key]
	if !ok || value == nil {
		return 0, false
	}
	switch v := value.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	case string:
		parsed, err := parseInteger(v)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

func parseInteger(text string) (int64, error) {
	var value int64
	if _, err := fmt.Sscan(strings.TrimSpace(text), &value); err != nil {
		return 0, err
	}
	return value, nil
}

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

// JobByID loads one job.
func (s *Store) JobByID(jobID int64) (Job, error) {
	row := s.DB().QueryRow("select "+strings.Join(jobColumns, ", ")+" from job where id=?", jobID)
	job, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return job, ErrJobNotFound
	}
	return job, err
}

// EnabledJobs lists jobs the scheduler should run.
func (s *Store) EnabledJobs(groupFilter any) ([]Job, error) {
	query := "select " + strings.Join(jobColumns, ", ") + " from job where enable=1"
	args := []any{}
	switch value := groupFilter.(type) {
	case nil:
		break
	case string:
		if value == "ungrouped" {
			query += " and groupId is null"
		}
	default:
		query += " and groupId=?"
		args = append(args, value)
	}
	return s.scanJobs(query, args...)
}

// AllJobs lists every job ordered like jobMapper.getJobList without a filter.
func (s *Store) AllJobs() ([]Job, error) {
	return s.scanJobs("select " + strings.Join(jobColumns, ", ") + " from job order by createTime desc ")
}

// JobsByGroup lists jobs of one group (or the ungrouped ones when nil).
func (s *Store) JobsByGroup(groupID *int64) ([]Job, error) {
	if groupID == nil {
		return s.scanJobs("select " + strings.Join(jobColumns, ", ") +
			" from job where groupId is null order by createTime desc ")
	}
	return s.scanJobs("select "+strings.Join(jobColumns, ", ")+
		" from job where groupId = ? order by createTime desc ", *groupID)
}

func (s *Store) scanJobs(query string, args ...any) ([]Job, error) {
	rows, err := s.DB().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// InsertJob inserts a job and returns its id, rejecting a duplicate
// (srcPath,dstPath,openlistId) the way the frozen unique constraint is surfaced.
func (s *Store) InsertJob(values map[string]any) (int64, error) {
	if groupID, ok := values["groupId"]; ok && groupID != nil {
		if err := s.requireGroup(groupID); err != nil {
			return 0, err
		}
	}
	query := "insert into job (enable, remark, srcPath, dstPath, openlistId, useCacheT, scanIntervalT, useCacheS, " +
		"scanIntervalS, method, sourceMode, interval, isCron, year, month, day, week, day_of_week, hour, " +
		"minute, second, start_date, end_date, exclude, minFileSize, maxFileSize, groupId) " +
		"values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
	id, err := s.Insert(query, jobArgs(values)...)
	if err != nil && isUniqueViolation(err) {
		return 0, ErrSameExists
	}
	return id, err
}

// UpdateJob rewrites every mutable column and optionally clears the snapshot.
func (s *Store) UpdateJob(jobID int64, values map[string]any, clearSnapshot bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if groupID, ok := values["groupId"]; ok && groupID != nil {
		var count int
		if err := tx.QueryRow("select count(*) from job_group where id=?", groupID).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			return ErrGroupNotFound
		}
	}
	query := "update job set enable=?, remark=?, srcPath=?, dstPath=?, openlistId=?, useCacheT=?, scanIntervalT=?, " +
		"useCacheS=?, scanIntervalS=?, method=?, sourceMode=?, interval=?, isCron=?, year=?, month=?, day=?, " +
		"week=?, day_of_week=?, hour=?, minute=?, second=?, start_date=?, end_date=?, exclude=?, " +
		"minFileSize=?, maxFileSize=?, groupId=? where id=?"
	args := append(jobArgs(values), jobID)
	result, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	if affected, rowsErr := result.RowsAffected(); rowsErr == nil && affected != 1 {
		return ErrJobNotFound
	}
	if clearSnapshot {
		if _, err := tx.Exec("delete from job_source_snapshot where jobId=?", jobID); err != nil {
			return err
		}
		if _, err := tx.Exec("delete from job_source_snapshot_meta where jobId=?", jobID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func jobArgs(values map[string]any) []any {
	keys := []string{"enable", "remark", "srcPath", "dstPath", "openlistId", "useCacheT", "scanIntervalT",
		"useCacheS", "scanIntervalS", "method", "sourceMode", "interval", "isCron", "year", "month", "day",
		"week", "day_of_week", "hour", "minute", "second", "start_date", "end_date", "exclude",
		"minFileSize", "maxFileSize", "groupId"}
	args := make([]any, 0, len(keys))
	for _, key := range keys {
		args = append(args, values[key])
	}
	return args
}

func (s *Store) requireGroup(groupID any) error {
	var count int
	if err := s.DB().QueryRow("select count(*) from job_group where id=?", groupID).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		return ErrGroupNotFound
	}
	return nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint") || strings.Contains(message, "constraint failed")
}

// SetJobEnable writes the enable flag (jobMapper.updateJobEnable).
func (s *Store) SetJobEnable(jobID, enable int64) error {
	_, err := s.Exec("update job set enable = ? where id = ?", enable, jobID)
	return err
}

// DeleteJob removes the job together with its snapshots, tasks and items.
func (s *Store) DeleteJob(jobID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	statements := []struct {
		query string
		args  []any
	}{
		{"delete from job_source_snapshot where jobId=?", []any{jobID}},
		{"delete from job_source_snapshot_meta where jobId=?", []any{jobID}},
		{"delete from job_task_item where taskId in (select id from job_task where jobId=?)", []any{jobID}},
		{"delete from job_task where jobId=?", []any{jobID}},
		{"delete from job where id=?", []any{jobID}},
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement.query, statement.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TaskRow is one job_task row.
type TaskRow struct {
	ID          int64
	JobID       int64
	Status      int64
	ErrMsg      *string
	RetryReason *string
	RunTime     *int64
	TaskNum     *string
	CreateTime  int64
}

var taskColumns = []string{"id", "jobId", "status", "errMsg", "retryReason", "runTime", "taskNum", "createTime"}

func scanTask(scan rowScanner) (TaskRow, error) {
	var (
		task        TaskRow
		errMsg      sql.NullString
		retryReason sql.NullString
		runTime     sql.NullInt64
		taskNum     sql.NullString
		createTime  sql.NullInt64
	)
	if err := scan.Scan(&task.ID, &task.JobID, &task.Status, &errMsg, &retryReason, &runTime,
		&taskNum, &createTime); err != nil {
		return task, err
	}
	task.ErrMsg = stringPtr(errMsg)
	task.RetryReason = stringPtr(retryReason)
	task.RunTime = intPtr(runTime)
	task.TaskNum = stringPtr(taskNum)
	if createTime.Valid {
		task.CreateTime = createTime.Int64
	}
	return task, nil
}

// TaskMap renders the task row for the API.
func (t TaskRow) TaskMap() map[string]any {
	return map[string]any{
		"id":         t.ID,
		"jobId":      t.JobID,
		"status":     t.Status,
		"errMsg":     nullable(t.ErrMsg),
		"runTime":    nullableInt(t.RunTime),
		"taskNum":    nullable(t.TaskNum),
		"createTime": t.CreateTime,
	}
}

// InsertTask creates a running task row and returns its id.
func (s *Store) InsertTask(jobID, runTime, status, fileRetry int64) (int64, error) {
	var started any = runTime
	if status == TaskStatusWaiting {
		started = nil
	}
	return s.Insert("insert into job_task (jobId, runTime, status, fileRetry) values (?, ?, ?, ?)",
		jobID, started, status, fileRetry)
}

// StartWaitingTask records when a queued task actually obtains execution capacity.
func (s *Store) StartWaitingTask(taskID, runTime int64) error {
	_, err := s.Exec("update job_task set status=1,runTime=? where id=? and status=0", runTime, taskID)
	return err
}

// SetTaskStatus writes a terminal task transition (jobMapper.updateJobTaskStatus).
func (s *Store) SetTaskStatus(taskID, status int64, errMsg, retryReason *string) error {
	_, err := s.Exec("update job_task set status=?, errMsg=?, retryReason=? where id=?",
		status, nullableParam(errMsg), nullableParam(retryReason), taskID)
	return err
}

func nullableParam(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

// AbortUnfinishedTasks marks tasks left running by a previous process as aborted.
func (s *Store) AbortUnfinishedTasks() error {
	_, err := s.Exec("update job_task set status=4 where status in (0, 1)")
	return err
}

// AbortUnfinishedTasksOfJob aborts the running tasks of one job (disabling it).
func (s *Store) AbortUnfinishedTasksOfJob(jobID int64) error {
	_, err := s.Exec("update job_task set status=4 where status in (0, 1) and jobId=?", jobID)
	return err
}

// DeleteOrphanRows removes rows whose job or task no longer exists.
func (s *Store) DeleteOrphanRows() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var removed int64
	for _, query := range []string{
		"delete from job_task where not exists (select 1 from job where job.id = job_task.jobId)",
		"delete from job_task_item where not exists (select 1 from job_task where job_task.id = job_task_item.taskId)",
		"delete from job_source_snapshot where not exists (select 1 from job where job.id = job_source_snapshot.jobId)",
		"delete from job_source_snapshot_meta where not exists (select 1 from job where job.id = job_source_snapshot_meta.jobId)",
	} {
		result, err := tx.Exec(query)
		if err != nil {
			return 0, err
		}
		if affected, err := result.RowsAffected(); err == nil {
			removed += affected
		}
	}
	return removed, tx.Commit()
}

// TaskByID loads one task row.
func (s *Store) TaskByID(taskID int64) (TaskRow, error) {
	row := s.DB().QueryRow("select "+strings.Join(taskColumns, ", ")+" from job_task where id=?", taskID)
	task, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return task, ErrTaskNotFound
	}
	return task, err
}

// Tasks lists the history of one job with the frozen pagination semantics.
func (s *Store) Tasks(jobID int64, params map[string]any) ([]map[string]any, int64, error) {
	query := "select " + strings.Join(taskColumns, ", ") +
		", (" + taskCanDelete + ") as canDelete" +
		" from job_task where jobId=? order by createTime desc "
	pageSize, hasPageSize := parseIntParam(params, "pageSize")
	pageNum, hasPageNum := parseIntParam(params, "pageNum")
	args := []any{jobID}
	if hasPageSize && hasPageNum {
		count, err := s.Scalar("select count(id) from job_task where jobId=?", jobID)
		if err != nil {
			return nil, 0, err
		}
		rows, err := s.QueryRows(query+"limit ? offset ?", jobID, pageSize, (pageNum-1)*pageSize)
		if err != nil {
			return nil, 0, err
		}
		return rows, asInt64(count), nil
	}
	rows, err := s.QueryRows(query, args...)
	return rows, 0, err
}

// LatestTasks returns the newest task per requested job, with item counters
// (jobMapper.getLatestJobTaskList).
func (s *Store) LatestTasks(jobIDs []int64) ([]map[string]any, error) {
	if len(jobIDs) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(jobIDs)), ",")
	query := `select
		task.id, task.jobId, task.status, task.errMsg, task.retryReason, task.runTime, task.taskNum,
		task.createTime,
		count(item.id) as itemAllNum,
		sum(case when item.status = 2 then 1 else 0 end) as itemSuccessNum,
		sum(case when item.status = 7 then 1 else 0 end) as itemFailNum,
		sum(case when item.status not in (0, 1, 2, 7) then 1 else 0 end) as itemOtherNum,
		count(case when item.status = 2 and item.isPath = 0 and item.type in (0, 2) then 1 end) as successFileNum,
		coalesce(sum(case when item.status = 2 and item.isPath = 0 and item.type in (0, 2)
		                  then item.fileSize end), 0) as successFileSize,
		coalesce(sum(case when item.status = 7 and item.isPath = 0 then item.fileSize end), 0) as failFileSize
	from job_task task
	left join job_task_item item on item.taskId = task.id
	where task.id in (
		select (select recent.id from job_task recent
		        where recent.jobId = job.id
		        order by recent.createTime desc, recent.id desc limit 1)
		from job where job.id in (` + placeholders + `)
	)
	group by task.id`
	args := make([]any, len(jobIDs))
	for i, id := range jobIDs {
		args[i] = id
	}
	return s.QueryRows(query, args...)
}

// TaskFileStats aggregates delivered/failed file counters per task.
func (s *Store) TaskFileStats(taskIDs []int64) ([]map[string]any, error) {
	if len(taskIDs) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(taskIDs)), ",")
	query := `with files as (
		select taskId, fileSize, rapidUpload,
		       case when status = 7 then 'failed' when type = 0 then 'copy'
		            when type = 1 then 'delete' else 'move' end as operation
		from job_task_item
		where taskId in (` + placeholders + `) and isPath = 0 and status in (2, 7) and type in (0, 1, 2)
	)
	select taskId, operation, count(*) as num, coalesce(sum(fileSize), 0) as bytes
	from (
		select taskId, operation, fileSize from files
		union all
		select taskId, 'rapidUpload', fileSize from files where rapidUpload = 1 and operation in ('copy', 'move')
	)
	group by taskId, operation`
	args := make([]any, len(taskIDs))
	for i, id := range taskIDs {
		args[i] = id
	}
	return s.QueryRows(query, args...)
}

// TaskItemCounts returns the frozen counter set (getCuTaskNum).
func (s *Store) TaskItemCounts(taskID int64) (map[string]int64, error) {
	counts := map[string]int64{}
	queries := map[string]struct {
		query string
		args  []any
	}{
		"waitNum":    {"select count(id) from job_task_item where status=0 and taskId=?", []any{taskID}},
		"runningNum": {"select count(id) from job_task_item where status=1 and taskId=?", []any{taskID}},
		"successNum": {"select count(id) from job_task_item where status=2 and taskId=?", []any{taskID}},
		"failNum":    {"select count(id) from job_task_item where status=7 and taskId=?", []any{taskID}},
		"otherNum":   {"select count(id) from job_task_item where status not in (0,1,2,7) and taskId=?", []any{taskID}},
		"allNum":     {"select count(id) from job_task_item where taskId=?", []any{taskID}},
	}
	for key, item := range queries {
		value, err := s.Scalar(item.query, item.args...)
		if err != nil {
			return nil, err
		}
		counts[key] = asInt64(value)
	}
	return counts, nil
}

// SetTaskNum stores the serialized result counters.
func (s *Store) SetTaskNum(taskID int64, taskNum string) error {
	_, err := s.Exec("update job_task set taskNum=? where id=?", taskNum, taskID)
	return err
}

// SetTaskNums writes several task counter payloads in one transaction.
func (s *Store) SetTaskNums(values map[int64]string) error {
	if len(values) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(values))
	for id := range values {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if _, err := tx.Exec("update job_task set taskNum=? where id=?", values[id], id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TaskItems lists the items of one task with the frozen filters and pagination.
func (s *Store) TaskItems(params map[string]any) ([]map[string]any, int64, error) {
	taskID, ok := parseIntParam(params, "taskId")
	if !ok {
		return nil, 0, fmt.Errorf("taskId is required")
	}
	query := "select * from job_task_item where taskId=? "
	args := []any{taskID}
	for _, filter := range []string{"status", "type", "rapidUpload"} {
		if value, ok := params[filter]; ok && value != nil {
			if status, ok := parseIntParam(params, "status"); filter == "status" && ok && status == -1 {
				query += "and status not in (0,1,2,7) "
				continue
			}
			query += "and " + filter + "=? "
			args = append(args, value)
		}
	}
	if search, ok := params["search"].(string); ok && search != "" {
		query += "and (instr(lower(coalesce(fileName,'')),lower(?))>0 or instr(lower(coalesce(srcPath,'')),lower(?))>0 or instr(lower(coalesce(dstPath,'')),lower(?))>0) "
		args = append(args, search, search, search)
	}
	query += "order by createTime desc, id desc "
	if files, _ := params["files"].(bool); files {
		query = query[:strings.Index(query, "order by")] + "order by case status when 1 then 0 when 0 then 1 when 7 then 2 when 2 then 3 else 4 end, coalesce(fileName,''), coalesce(srcPath,''), coalesce(dstPath,''), type, id "
	}
	pageSize, hasPageSize := parseIntParam(params, "pageSize")
	pageNum, hasPageNum := parseIntParam(params, "pageNum")
	if hasPageSize && hasPageNum {
		countQuery := query[:strings.Index(query, "order by")]
		count, err := s.Scalar("select count(*) from ("+countQuery+") ", args...)
		if err != nil {
			return nil, 0, err
		}
		rows, err := s.QueryRows(query+"limit ? offset ?",
			append(args, pageSize, (pageNum-1)*pageSize)...)
		if err != nil {
			return nil, 0, err
		}
		return rows, asInt64(count), nil
	}
	rows, err := s.QueryRows(query, args...)
	return rows, 0, err
}

// TaskSuccessBytes sums the sizes of the files a task delivered
// (taskService.updateJobTaskStatus's sumSize).
func (s *Store) TaskSuccessBytes(taskID int64) (int64, error) {
	value, err := s.Scalar("select coalesce(sum(fileSize), 0) from job_task_item "+
		"where taskId=? and status=2 and fileSize is not null", taskID)
	if err != nil {
		return 0, err
	}
	return asInt64(value), nil
}

// DeleteTaskItemsOfTask removes the items of one task (taskService.removeTask).
func (s *Store) DeleteTaskItemsOfTask(taskID int64) error {
	_, err := s.Exec("delete from job_task_item where taskId=?", taskID)
	return err
}

// DeleteTaskRow removes one task row.
func (s *Store) DeleteTaskRow(taskID int64) error {
	_, err := s.Exec("delete from job_task where id=?", taskID)
	return err
}

// UpsertTaskItems writes item records, replacing the row that already exists for the
// same (taskId, srcPath, dstPath, fileName, type).
//
// A run reports each delivered file as soon as it finishes (so a crash loses at most
// the file in flight) and then commits the full result set at the end; without the
// upsert that final write would duplicate every reported row. The job_task_item table
// has no unique constraint, so the replacement is done explicitly in one transaction.
func (s *Store) UpsertTaskItems(items []map[string]any) error {
	if len(items) == 0 {
		return nil
	}
	now := time.Now().Unix()
	type itemRow struct {
		taskID         any
		srcPath        any
		dstPath        any
		isPath         int64
		fileName       any
		fileSize       any
		opType         any
		openlistTaskID any
		status         any
		errMsg         any
		retryReason    any
		rapidUpload    int64
		createTime     any
	}
	rows := make([]itemRow, 0, len(items))
	keys := make([][5]any, 0, len(items))
	for _, item := range items {
		createTime, ok := item["createTime"]
		if !ok || createTime == nil {
			createTime = now
		}
		alphaTask, hasOpenListTask := item["openlistTaskId"]
		if !hasOpenListTask {
			alphaTask = nil
		}
		rows = append(rows, itemRow{
			taskID: item["taskId"], srcPath: item["srcPath"], dstPath: item["dstPath"],
			isPath: boolToInt(item["isPath"]), fileName: item["fileName"], fileSize: item["fileSize"],
			opType: item["type"], openlistTaskID: alphaTask, status: item["status"], errMsg: item["errMsg"],
			retryReason: item["retryReason"], rapidUpload: boolToInt(item["rapidUpload"]),
			createTime: createTime,
		})
		keys = append(keys, [5]any{item["taskId"], item["srcPath"], item["dstPath"],
			item["fileName"], item["type"]})
	}
	return s.withTx(func(tx *sql.Tx) error {
		const deleteQuery = "delete from job_task_item where taskId=? and srcPath is ? and dstPath is ? " +
			"and fileName is ? and type is ?"
		const insertQuery = "insert into job_task_item (taskId, srcPath, dstPath, isPath, fileName, " +
			"fileSize, type, openlistTaskId, status, errMsg, retryReason, rapidUpload, createTime) " +
			"values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
		for i, row := range rows {
			key := keys[i]
			if _, err := tx.Exec(deleteQuery, key[0], key[1], key[2], key[3], key[4]); err != nil {
				return err
			}
			if _, err := tx.Exec(insertQuery, row.taskID, row.srcPath, row.dstPath, row.isPath,
				row.fileName, row.fileSize, row.opType, row.openlistTaskID, row.status, row.errMsg,
				row.retryReason, row.rapidUpload, row.createTime); err != nil {
				return err
			}
		}
		return nil
	})
}

// InsertTaskItems writes the finished item records in one statement.
func (s *Store) InsertTaskItems(items []map[string]any) error {
	if len(items) == 0 {
		return nil
	}
	now := time.Now().Unix()
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		row := map[string]any{}
		for key, value := range item {
			row[key] = value
		}
		if _, ok := row["rapidUpload"]; !ok {
			row["rapidUpload"] = false
		}
		if _, ok := row["createTime"]; !ok || row["createTime"] == nil {
			row["createTime"] = now
		}
		rows = append(rows, row)
	}
	return s.withTx(func(tx *sql.Tx) error {
		query := "insert into job_task_item (taskId, srcPath, dstPath, isPath, fileName, fileSize, type, " +
			"openlistTaskId, status, errMsg, retryReason, rapidUpload, createTime) " +
			"values (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
		for _, row := range rows {
			if _, err := tx.Exec(query, row["taskId"], row["srcPath"], row["dstPath"],
				boolToInt(row["isPath"]), row["fileName"], row["fileSize"], row["type"], row["openlistTaskId"],
				row["status"], row["errMsg"], row["retryReason"], boolToInt(row["rapidUpload"]),
				row["createTime"]); err != nil {
				return err
			}
		}
		return nil
	})
}

func boolToInt(value any) int64 {
	switch v := value.(type) {
	case bool:
		if v {
			return 1
		}
		return 0
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	}
	return 0
}

func (s *Store) withTx(fn func(*sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ClaimFileRetries claims the failed items of one task for a single run
// (jobMapper.claimFileRetries). It returns the run id and the claimed items.
func (s *Store) ClaimFileRetries(sourceTaskID, jobID int64, itemID *int64, retryID *int64) (*int64, []map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	query := "select i.*, coalesce(i.lastRetryStatus, r.status) as previousStatus " +
		"from job_task_item i join job_task t on t.id=i.taskId " +
		"left join job_task r on r.id=i.retryTaskId " +
		"where t.id=? and t.jobId=? and t.status>1 and i.status=7 and i.isPath=0 " +
		"and i.type in (0,1,2) and i.fileName != '' "
	args := []any{sourceTaskID, jobID}
	if itemID != nil {
		query += "and i.id=? "
		args = append(args, *itemID)
	}
	query += "order by i.id"
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	var candidates []map[string]any
	for rows.Next() {
		values := make([]any, len(columns))
		scan := make([]any, len(columns))
		for i := range values {
			scan[i] = &values[i]
		}
		if err := rows.Scan(scan...); err != nil {
			return nil, nil, err
		}
		row := make(map[string]any, len(columns))
		for i, name := range columns {
			if raw, ok := values[i].([]byte); ok {
				row[name] = string(raw)
			} else {
				row[name] = values[i]
			}
		}
		candidates = append(candidates, row)
	}
	if len(candidates) == 0 && itemID != nil {
		return nil, nil, ErrFileRetryIneligible
	}
	items := make([]map[string]any, 0, len(candidates))
	for _, row := range candidates {
		// An item that was never retried has no previous status at all, which is
		// eligible; only a run that already reached 0/1/2 means "already handled"
		// (the frozen filter is "previousStatus not in (0, 1, 2)").
		if previous, isNumber := row["previousStatus"].(int64); isNumber {
			if previous == 0 || previous == 1 || previous == 2 {
				continue
			}
		}
		if retryID != nil {
			if existing, ok := row["retryTaskId"].(int64); ok && existing == *retryID {
				continue
			}
		}
		items = append(items, row)
	}
	if len(items) == 0 {
		if itemID != nil {
			return nil, nil, ErrFileRetryAlreadyRetried
		}
		return retryID, nil, nil
	}
	var runID int64
	if retryID == nil {
		runID, err = insertTaskTx(tx, jobID, time.Now().Unix(), TaskStatusRunning, 1)
		if err != nil {
			return nil, nil, err
		}
	} else {
		runID = *retryID
	}
	for _, row := range items {
		id, _ := row["id"].(int64)
		if _, err := tx.Exec("update job_task_item set retryTaskId=?, lastRetryStatus=null, "+
			"lastRetryError=null, lastRetryReason=null where id=?", runID, id); err != nil {
			return nil, nil, err
		}
		row["retryTaskId"] = runID
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return &runID, items, nil
}

func insertTaskTx(tx *sql.Tx, jobID, runTime, status, fileRetry int64) (int64, error) {
	result, err := tx.Exec("insert into job_task (jobId,runTime,status,fileRetry) values (?,?,?,?)",
		jobID, runTime, status, fileRetry)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// ErrFileRetryIneligible and ErrFileRetryAlreadyRetried are file_retry_* keys.
var (
	ErrFileRetryIneligible     = errors.New("file_retry_ineligible")
	ErrFileRetryAlreadyRetried = errors.New("file_retry_already_retried")
)

// SaveFileRetryResult records one retried item's outcome.
func (s *Store) SaveFileRetryResult(retryID, itemID, status int64, errMsg, retryReason *string) error {
	_, err := s.Exec("update job_task_item set lastRetryStatus=?, lastRetryError=?, "+
		"lastRetryReason=? where id=? and retryTaskId=?",
		status, nullableParam(errMsg), nullableParam(retryReason), itemID, retryID)
	return err
}

// FileRetryResults reads the run rows referenced by retried items.
func (s *Store) FileRetryResults(taskIDs []int64) ([]map[string]any, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fileRetryResults(s.db, taskIDs)
}

func fileRetryResults(q queryer, taskIDs []int64) ([]map[string]any, error) {
	if len(taskIDs) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(taskIDs)), ",")
	query := "select t.id,t.jobId,t.status,coalesce(t.errMsg,i.errMsg) as errMsg, " +
		"coalesce(t.retryReason,i.retryReason) as retryReason from job_task t " +
		"left join job_task_item i on t.errMsg is null and t.retryReason is null and i.id=(" +
		"select id from job_task_item where taskId=t.id and status=7 order by id limit 1) " +
		"where t.id in (" + placeholders + ")"
	args := make([]any, len(taskIDs))
	for i, id := range taskIDs {
		args[i] = id
	}
	return queryRows(q, query, args...)
}

// SetItemStatusMany updates item statuses in one transaction.
func (s *Store) SetItemStatusMany(items []map[string]any) error {
	if len(items) == 0 {
		return nil
	}
	return s.withTx(func(tx *sql.Tx) error {
		for _, item := range items {
			if _, err := tx.Exec("update job_task_item set status=?, progress=?, errMsg=? where id=?",
				item["status"], item["progress"], item["errMsg"], item["id"]); err != nil {
				return err
			}
		}
		return nil
	})
}

// MarshalTaskNum serializes the counter payload exactly like json.dumps would.
func MarshalTaskNum(values map[string]any) (string, error) {
	payload, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

// StoreTaskNum writes the counters for one task.
func (s *Store) StoreTaskNum(taskID int64, values map[string]any) error {
	payload, err := MarshalTaskNum(values)
	if err != nil {
		return err
	}
	return s.SetTaskNum(taskID, payload)
}

// Group row helpers -------------------------------------------------------

// GroupOverview renders the frozen jobGroupMapper.overview payload.
func (s *Store) GroupOverview(includeJobs bool) (map[string]any, error) {
	groups, err := s.QueryRows("select g.id, g.name, g.sortOrder, g.createTime, count(j.id) as jobCount " +
		"from job_group g left join job j on j.groupId = g.id " +
		"group by g.id order by g.sortOrder asc, g.id asc")
	if err != nil {
		return nil, err
	}
	total, err := s.Scalar("select count(id) from job")
	if err != nil {
		return nil, err
	}
	ungrouped, err := s.Scalar("select count(id) from job where groupId is null")
	if err != nil {
		return nil, err
	}
	result := map[string]any{
		"groups":         emptyIfNil(groups),
		"totalCount":     asInt64(total),
		"ungroupedCount": asInt64(ungrouped),
	}
	if includeJobs {
		jobs, err := s.QueryRows("select id, remark, srcPath, dstPath, enable, groupId from job " +
			"order by createTime desc, id desc")
		if err != nil {
			return nil, err
		}
		result["jobs"] = emptyIfNil(jobs)
	}
	return result, nil
}

func emptyIfNil(rows []map[string]any) []map[string]any {
	if rows == nil {
		return []map[string]any{}
	}
	return rows
}

// GroupNames maps group ids to their names.
func (s *Store) GroupNames(groupIDs []int64) (map[int64]string, error) {
	names := map[int64]string{}
	if len(groupIDs) == 0 {
		return names, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(groupIDs)), ",")
	args := make([]any, len(groupIDs))
	for i, id := range groupIDs {
		args[i] = id
	}
	rows, err := s.QueryRows("select id, name from job_group where id in ("+placeholders+")", args...)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		id, _ := row["id"].(int64)
		name, _ := row["name"].(string)
		names[id] = name
	}
	return names, nil
}

// CreateGroup inserts a group with the next sort order.
func (s *Store) CreateGroup(name string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var nextOrder int64
	if err := tx.QueryRow("select coalesce(max(sortOrder), 0) + 1 from job_group").Scan(&nextOrder); err != nil {
		return nil, err
	}
	result, err := tx.Exec("insert into job_group (name, sortOrder) values (?, ?)", name, nextOrder)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrGroupNameExists
		}
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	var (
		row        = map[string]any{"id": id, "name": name, "sortOrder": nextOrder, "jobCount": int64(0)}
		createTime sql.NullInt64
	)
	if err := tx.QueryRow("select createTime from job_group where id=?", id).Scan(&createTime); err == nil && createTime.Valid {
		row["createTime"] = createTime.Int64
	}
	return row, tx.Commit()
}

// RenameGroup renames a group and returns its refreshed overview row.
func (s *Store) RenameGroup(groupID int64, name string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.Exec("update job_group set name=? where id=?", name, groupID)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrGroupNameExists
		}
		return nil, err
	}
	if affected, err := result.RowsAffected(); err == nil && affected != 1 {
		return nil, ErrGroupNotFound
	}
	row := map[string]any{}
	var (
		id         int64
		storedName string
		sortOrder  int64
		createTime sql.NullInt64
		jobCount   int64
	)
	query := "select g.id, g.name, g.sortOrder, g.createTime, count(j.id) as jobCount " +
		"from job_group g left join job j on j.groupId = g.id where g.id=? group by g.id"
	if err := tx.QueryRow(query, groupID).Scan(&id, &storedName, &sortOrder, &createTime, &jobCount); err != nil {
		return nil, err
	}
	row["id"] = id
	row["name"] = storedName
	row["sortOrder"] = sortOrder
	row["createTime"] = nullableInt(intPtr(createTime))
	row["jobCount"] = jobCount
	return row, tx.Commit()
}

// RemoveGroup deletes a group and ungroups its jobs; it returns the affected job ids.
func (s *Store) RemoveGroup(groupID int64) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRow("select count(*) from job_group where id=?", groupID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, ErrGroupNotFound
	}
	rows, err := tx.Query("select id from job where groupId=?", groupID)
	if err != nil {
		return nil, err
	}
	var affected []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		affected = append(affected, id)
	}
	rows.Close()
	if _, err := tx.Exec("update job set groupId=null where groupId=?", groupID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec("delete from job_group where id=?", groupID); err != nil {
		return nil, err
	}
	return affected, tx.Commit()
}

// AssignJobs moves the given jobs into a group (nil means ungrouped).
func (s *Store) AssignJobs(jobIDs []int64, groupID *int64) ([]int64, error) {
	if len(jobIDs) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if groupID != nil {
		var count int
		if err := tx.QueryRow("select count(*) from job_group where id=?", *groupID).Scan(&count); err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, ErrGroupNotFound
		}
	}
	existing, err := existingJobIDs(tx, jobIDs)
	if err != nil {
		return nil, err
	}
	if len(existing) != len(jobIDs) {
		return nil, ErrGroupJobMissing
	}
	for _, id := range jobIDs {
		if _, err := tx.Exec("update job set groupId=? where id=?", nullableInt(groupID), id); err != nil {
			return nil, err
		}
	}
	return jobIDs, tx.Commit()
}

// SetGroupJobs replaces the membership of one group.
func (s *Store) SetGroupJobs(groupID int64, jobIDs []int64) (map[string][]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRow("select count(*) from job_group where id=?", groupID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, ErrGroupNotFound
	}
	if len(jobIDs) > 0 {
		existing, err := existingJobIDs(tx, jobIDs)
		if err != nil {
			return nil, err
		}
		if len(existing) != len(jobIDs) {
			return nil, ErrGroupJobMissing
		}
	}
	current := map[int64]bool{}
	rows, err := tx.Query("select id from job where groupId=?", groupID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		current[id] = true
	}
	rows.Close()
	desired := map[int64]bool{}
	for _, id := range jobIDs {
		desired[id] = true
	}
	var removed, added []int64
	for id := range current {
		if !desired[id] {
			removed = append(removed, id)
		}
	}
	for id := range desired {
		if !current[id] {
			added = append(added, id)
		}
	}
	sort.Slice(removed, func(a, b int) bool { return removed[a] < removed[b] })
	sort.Slice(added, func(a, b int) bool { return added[a] < added[b] })
	for _, id := range removed {
		if _, err := tx.Exec("update job set groupId=null where groupId=? and id=?", groupID, id); err != nil {
			return nil, err
		}
	}
	for _, id := range added {
		if _, err := tx.Exec("update job set groupId=? where id=?", groupID, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return map[string][]int64{"added": added, "removed": removed}, nil
}

func existingJobIDs(tx *sql.Tx, jobIDs []int64) (map[int64]bool, error) {
	existing := map[int64]bool{}
	if len(jobIDs) == 0 {
		return existing, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(jobIDs)), ",")
	args := make([]any, len(jobIDs))
	for i, id := range jobIDs {
		args[i] = id
	}
	rows, err := tx.Query("select id from job where id in ("+placeholders+")", args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		existing[id] = true
	}
	rows.Close()
	return existing, nil
}

// Link row helpers --------------------------------------------------------

// LinkOverview renders jobLinkMapper.overview.
func (s *Store) LinkOverview() (map[string]any, error) {
	jobs, err := s.QueryRows("select id, remark from job order by id")
	if err != nil {
		return nil, err
	}
	rows, err := s.QueryRows("select l.*, t.target from job_link l join job_link_target t " +
		"on l.id=t.linkId order by l.id desc,t.target")
	if err != nil {
		return nil, err
	}
	var order []int64
	byID := map[int64]map[string]any{}
	for _, row := range rows {
		target := row["target"]
		delete(row, "target")
		id, _ := row["id"].(int64)
		rule, seen := byID[id]
		if !seen {
			rule = map[string]any{}
			for key, value := range row {
				rule[key] = value
			}
			byID[id] = rule
			order = append(order, id)
		}
		targets, _ := rule["targets"].([]any)
		rule["targets"] = append(targets, target)
	}
	rules := make([]any, 0, len(order))
	for _, id := range order {
		rule := byID[id]
		if _, ok := rule["targets"]; !ok {
			rule["targets"] = []any{}
		}
		rules = append(rules, rule)
	}
	return map[string]any{"jobs": emptyIfNil(jobs), "rules": rules}, nil
}

// CreateLink inserts a link after checking existence and cycles.
func (s *Store) CreateLink(source int64, targets []int64, condition string, minutes int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireJobs(tx, append([]int64{source}, targets...)); err != nil {
		return 0, err
	}
	if err := assertNoCycle(tx, source, targets, nil); err != nil {
		return 0, err
	}
	result, err := tx.Exec("insert into job_link(source,condition,minutes) values (?,?,?)",
		source, condition, minutes)
	if err != nil {
		return 0, err
	}
	linkID, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, target := range targets {
		if _, err := tx.Exec("insert into job_link_target values (?,?)", linkID, target); err != nil {
			return 0, err
		}
	}
	return linkID, tx.Commit()
}

// UpdateLink rewrites a link and prunes stale pending dispatches.
func (s *Store) UpdateLink(linkID, source int64, targets []int64, condition string, minutes int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var previousSource int64
	if err := tx.QueryRow("select source from job_link where id=?", linkID).Scan(&previousSource); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLinkNotFound
		}
		return err
	}
	if err := requireJobs(tx, append([]int64{source}, targets...)); err != nil {
		return err
	}
	if err := assertNoCycle(tx, source, targets, &linkID); err != nil {
		return err
	}
	if _, err := tx.Exec("update job_link set source=?, condition=?, minutes=? where id=?",
		source, condition, minutes, linkID); err != nil {
		return err
	}
	if _, err := tx.Exec("delete from job_link_target where linkId=?", linkID); err != nil {
		return err
	}
	for _, target := range targets {
		if _, err := tx.Exec("insert into job_link_target values (?,?)", linkID, target); err != nil {
			return err
		}
	}
	if previousSource != source {
		if _, err := tx.Exec("delete from job_dispatch where linkId=? and result is null", linkID); err != nil {
			return err
		}
	} else {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(targets)), ",")
		args := []any{linkID}
		for _, target := range targets {
			args = append(args, target)
		}
		if _, err := tx.Exec("delete from job_dispatch where linkId=? and result is null and target not in ("+
			placeholders+")", args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func requireJobs(tx *sql.Tx, jobIDs []int64) error {
	existing, err := existingJobIDs(tx, jobIDs)
	if err != nil {
		return err
	}
	for _, id := range jobIDs {
		if !existing[id] {
			return ErrLinkJobMissing
		}
	}
	return nil
}

// assertNoCycle rejects a link whose targets can already reach its source
// (jobLinkMapper._assert_no_cycle).
func assertNoCycle(tx *sql.Tx, source int64, targets []int64, excludeLinkID *int64) error {
	query := "select source,target from job_link join job_link_target on id=linkId"
	args := []any{}
	if excludeLinkID != nil {
		query += " where id!=?"
		args = append(args, *excludeLinkID)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	edges := map[int64][]int64{}
	for rows.Next() {
		var from, to int64
		if err := rows.Scan(&from, &to); err != nil {
			return err
		}
		edges[from] = append(edges[from], to)
	}
	seen := map[int64]bool{}
	todo := append([]int64{}, targets...)
	for len(todo) > 0 {
		node := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if node == source {
			return ErrLinkCycle
		}
		if !seen[node] {
			seen[node] = true
			todo = append(todo, edges[node]...)
		}
	}
	return nil
}

// FinishAndEnqueueTask persists a terminal transition together with its deliveries.
func (s *Store) FinishAndEnqueueTask(taskID, status int64, errMsg *string, finished int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.Exec("update job_task set status=?,errMsg=? where id=? and status in (0,1)",
		status, nullableParam(errMsg), taskID)
	if err != nil {
		return false, err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return false, tx.Commit()
	}
	result, err = tx.Exec("insert into job_dispatch(linkId,target,due) "+
		"select l.id,t.target,?+l.minutes*60 from job_task j "+
		"join job_link l on l.source=j.jobId join job_link_target t on t.linkId=l.id "+
		"where j.id=? and (?=2 or (?=3 and l.condition='finished'))",
		finished, taskID, status, status)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return affected > 0, nil
}

// DueDispatches lists the deliveries whose due time has passed.
func (s *Store) DueDispatches(now int64) ([]map[string]any, error) {
	return s.QueryRows("select id,target from job_dispatch where result is null and due<=? "+
		"order by due,id limit 256", now)
}

// ClaimDispatch marks a delivery as launching; it returns false when another
// worker already claimed it.
func (s *Store) ClaimDispatch(dispatchID, now int64) (bool, error) {
	affected, err := s.Exec("update job_dispatch set result='launching',runTime=? "+
		"where id=? and result is null", now, dispatchID)
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

// SetDispatchResult records the outcome of one delivery.
func (s *Store) SetDispatchResult(dispatchID int64, result string, detail *string) error {
	_, err := s.Exec("update job_dispatch set result=?,detail=? where id=?", result, nullableParam(detail), dispatchID)
	return err
}

// RecoverInterruptedDispatches fails the deliveries a dead process left launching.
func (s *Store) RecoverInterruptedDispatches() error {
	_, err := s.Exec("update job_dispatch set result='failed',detail='link_interrupted' " +
		"where result='launching'")
	return err
}

// LinkHistory pages one link's dispatch history (20 rows per page).
func (s *Store) LinkHistory(linkID int64, page int64) (map[string]any, error) {
	if page < 1 {
		page = 1
	}
	count, err := s.Scalar("select count(*) from job_dispatch where linkId=? and result in "+
		"('executed','skipped','failed')", linkID)
	if err != nil {
		return nil, err
	}
	rows, err := s.QueryRows("select id,target,runTime,result,detail from job_dispatch where linkId=? "+
		"and result in ('executed','skipped','failed') order by runTime desc,id desc limit 20 offset ?",
		linkID, (page-1)*20)
	if err != nil {
		return nil, err
	}
	return map[string]any{"count": asInt64(count), "rows": emptyIfNil(rows)}, nil
}

// ClearDispatches deletes finished history (all links when linkID is nil).
func (s *Store) ClearDispatches(linkID *int64) error {
	if linkID == nil {
		_, err := s.Exec("delete from job_dispatch where result in ('executed','skipped','failed')")
		return err
	}
	_, err := s.Exec("delete from job_dispatch where result in ('executed','skipped','failed') and linkId=?", *linkID)
	return err
}

// RemoveLink deletes a link (its targets and dispatches cascade by trigger).
func (s *Store) RemoveLink(linkID int64) error {
	_, err := s.Exec("delete from job_link where id=?", linkID)
	return err
}
