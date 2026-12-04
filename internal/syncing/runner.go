// Package syncing is the one place where the job layer's SyncRunner seam meets
// the real synchronization body in internal/sync.
//
// It exists so neither side has to know the other: internal/jobs owns the run
// (task rows, quotas, terminal status) and internal/sync owns scan, plan and
// transfer. This package only flattens jobs.Ticket onto sync.Task and maps the
// result back to the job layer.
package syncing

import (
	"context"
	"encoding/json"
	"time"

	"opensync/internal/config"
	"opensync/internal/engine"
	"opensync/internal/jobs"
	"opensync/internal/repository"
	"opensync/internal/sync"
)

// Deps is what the adapter needs from its owner (cmd/opensync).
type Deps struct {
	Store   *repository.Store
	Engines EngineLookup
	Config  *config.Config
}

// EngineLookup is the subset of engines.Service the adapter calls.
type EngineLookup interface {
	Client(ctx context.Context, id int64) (engine.Client, error)
}

// Runner implements jobs.SyncRunner on top of sync.Runner.
type Runner struct {
	deps   Deps
	cache  *sync.DirectoryCache
	quotas copyQuotas
}

// NewRunner builds the production SyncRunner.
func NewRunner(deps Deps) *Runner {
	return &Runner{deps: deps, cache: sync.NewDirectoryCache(sync.NewSQLCacheStore(deps.Store))}
}

// Run executes one job run. It opens no database write transaction: progress is
// persisted only through ticket.Report, and the source snapshot is read through
// the store.
func (r *Runner) Run(ctx context.Context, ticket jobs.Ticket) (jobs.Result, error) {
	if ticket.Job.OpenListID == nil {
		return jobs.Result{}, jobs.Error("openlist_not_found")
	}
	client, err := r.deps.Engines.Client(ctx, *ticket.Job.OpenListID)
	if err != nil {
		return jobs.Result{}, err
	}

	job := sync.Job{
		ID:            ticket.Job.ID,
		SrcPath:       ticket.Job.SrcPath,
		DstPaths:      sync.Targets(ticket.Job.DstPath),
		Method:        int(ticket.Job.Method),
		SourceMode:    int(ticket.Job.SourceMode),
		UseCacheS:     ticket.Job.UseCacheS != 0,
		ScanIntervalS: time.Duration(ticket.Job.ScanIntervalS) * time.Second,
		UseCacheT:     ticket.Job.UseCacheT != 0,
		ScanIntervalT: time.Duration(ticket.Job.ScanIntervalT) * time.Second,
		MinFileSize:   ticket.Job.MinFileSize,
		MaxFileSize:   ticket.Job.MaxFileSize,
		FullScanDays:  r.deps.Config.Float(config.ConfigKeySourceFullScanDays),
	}
	if ticket.Job.Exclude != nil {
		job.Exclude = sync.ParseExclude(*ticket.Job.Exclude)
	}

	runner := &sync.Runner{
		Job:    job,
		Client: client,
		Cache:  r.cache,
	}
	engineID := *ticket.Job.OpenListID
	limit := r.concurrency(engineID)
	task := sync.Task{
		ScanFinished: ticket.ScanFinished,
		TaskID:       ticket.TaskID,
		AcquireCopy: func(ctx context.Context, destination string) (func(), error) {
			key := copyTarget{engineID: engineID}
			capacity := limit
			if internal, ok := client.(*engine.InternalClient); ok {
				mount, _, err := internal.Resolve(destination)
				if err != nil {
					return nil, err
				}
				key.mountID = mount.ID
				capacity = mount.CopyConcurrency
			}
			return r.quotas.acquire(ctx, key, capacity)
		},
		Timeout:  time.Duration(r.deps.Config.Int(config.ConfigKeyTimeout)) * time.Hour,
		Now:      func() time.Time { return time.Unix(ticket.Now(), 0) },
		Report:   func(item sync.Item) error { return ticket.Report(toJobsItem(item)) },
		Snapshot: func() (sync.Snapshot, error) { return r.loadSnapshot(ticket.Job.ID) },
	}
	if ticket.Progress != nil {
		task.Progress = func(item sync.Item) { ticket.Progress(toJobsItem(item)) }
	}
	task.Checkpoint = func(entries []sync.Entry) error {
		rows := make([]repository.SourceEntry, 0, len(entries))
		for _, entry := range entries {
			rows = append(rows, repository.SourceEntry{Path: entry.Path, IsDir: entry.IsDir, Size: entry.Size, Fingerprint: emptyToNil(entry.Fingerprint)})
		}
		return r.deps.Store.SaveSourceView(ticket.Job, rows, false, false, ticket.Now())
	}
	if ticket.NextRetry != nil {
		return runRetries(ctx, runner, task, ticket)
	}
	result, err := runner.Run(ctx, task)
	return toJobsResult(result), err
}

// concurrency reads the engine's configured transfer quota. The column lives on
// the openlist row, not on the client, and engine.Engine.Normalize applies the
// frozen default when it is unset.
func (r *Runner) concurrency(engineID int64) int {
	rows, err := r.deps.Store.QueryRows("select copyConcurrency from openlist_list where id=?", engineID)
	if err != nil || len(rows) == 0 {
		return engine.DefaultCopyConcurrency
	}
	value := toInt64(rows[0]["copyConcurrency"])
	normalized := engine.Engine{CopyConcurrency: int(value)}.Normalize()
	return normalized.CopyConcurrency
}

// loadSnapshot reads the committed source view the run diffs against.
func (r *Runner) loadSnapshot(jobID int64) (sync.Snapshot, error) {
	snapshot := sync.Snapshot{}
	meta, err := r.deps.Store.QueryRows(
		"select initialized, fullScanTime from job_source_snapshot_meta where jobId=?", jobID)
	if err != nil {
		return snapshot, err
	}
	if len(meta) > 0 {
		snapshot.Initialized = toInt64(meta[0]["initialized"]) != 0
		snapshot.FullScanTime = toInt64(meta[0]["fullScanTime"])
	}
	rows, err := r.deps.Store.QueryRows(
		"select path, isDir, size, fingerprint from job_source_snapshot where jobId=? order by path", jobID)
	if err != nil {
		return snapshot, err
	}
	if len(rows) == 0 {
		return snapshot, nil
	}
	snapshot.Entries = make([]sync.Entry, 0, len(rows))
	for _, row := range rows {
		entry := sync.Entry{
			Path:        toString(row["path"]),
			IsDir:       toInt64(row["isDir"]) != 0,
			Fingerprint: toString(row["fingerprint"]),
		}
		if row["size"] != nil {
			size := toInt64(row["size"])
			entry.Size = &size
		}
		snapshot.Entries = append(snapshot.Entries, entry)
	}
	return snapshot, nil
}

// toJobsItem maps one reported item onto the job layer record.
func toJobsItem(item sync.Item) jobs.Item {
	out := jobs.Item{
		SrcPath:        toString(item.SrcPath),
		DstPath:        toString(item.DstPath),
		IsPath:         item.IsPath,
		FileName:       toString(item.FileName),
		FileSize:       item.FileSize,
		Type:           int64(item.Type),
		OpenListTaskID: item.OpenListTaskID,
		Status:         int64(item.Status),
		RapidUpload:    item.RapidUpload,
		ErrMsg:         item.ErrMsg,
	}
	if item.Reason != nil {
		raw, _ := json.Marshal(append([]string{item.Reason.Code}, item.Reason.Params...))
		out.RetryReason = emptyToNil(string(raw))
	}
	progress := item.Progress
	out.Progress = &progress
	return out
}

// toJobsResult maps the run result back to the job layer.
func toJobsResult(result sync.Result) jobs.Result {
	out := jobs.Result{
		Status:             int64(result.Status),
		SourceScanComplete: result.SourceScanComplete,
		FullScan:           result.FullScan,
		Moved:              result.Moved,
	}
	if len(result.Items) > 0 {
		out.Items = make([]jobs.Item, 0, len(result.Items))
		for _, item := range result.Items {
			out.Items = append(out.Items, toJobsItem(item))
		}
	}
	if len(result.SourceEntries) > 0 {
		out.SourceEntries = make([]jobs.SourceEntry, 0, len(result.SourceEntries))
		for _, entry := range result.SourceEntries {
			out.SourceEntries = append(out.SourceEntries, jobs.SourceEntry{
				Path:        entry.Path,
				IsDir:       entry.IsDir,
				Size:        entry.Size,
				Fingerprint: emptyToNil(entry.Fingerprint),
			})
		}
	}
	return out
}

func runRetries(ctx context.Context, runner *sync.Runner, task sync.Task, ticket jobs.Ticket) (jobs.Result, error) {
	total := jobs.Result{Status: sync.TaskSuccess}
	for ctx.Err() == nil {
		row := ticket.NextRetry()
		if row == nil {
			break
		}
		item := sync.Item{TaskID: toInt64(row["taskId"]), ID: toInt64(row["id"]), Type: int(toInt64(row["type"])), SrcPath: emptyToNil(toString(row["srcPath"])), DstPath: emptyToNil(toString(row["dstPath"])), FileName: emptyToNil(toString(row["fileName"]))}
		if row["fileSize"] != nil {
			size := toInt64(row["fileSize"])
			item.FileSize = &size
		}
		result, err := runner.Retry(ctx, task, []sync.Item{item})
		total.Items = append(total.Items, toJobsResult(result).Items...)
		status := int64(result.Status)
		var message, reason *string
		for _, record := range result.Items {
			if record.Status == sync.StatusSuccess {
				continue
			}
			message = record.ErrMsg
			if record.Reason != nil {
				reason = toJobsItem(record).RetryReason
			}
			break
		}
		if err != nil {
			status = sync.TaskFailed
			message = emptyToNil(err.Error())
		}
		if ctx.Err() == context.DeadlineExceeded {
			status = sync.TaskTimeout
		} else if ctx.Err() != nil {
			status = sync.TaskAborted
		}
		if saveErr := ticket.FinishRetry(item.ID, status, message, reason); saveErr != nil {
			return total, saveErr
		}
		if err != nil {
			return total, err
		}
		if status != sync.TaskSuccess {
			total.Status = status
		}
	}
	return total, ctx.Err()
}

func emptyToNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func toString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case *string:
		if typed != nil {
			return *typed
		}
	}
	return ""
}

func toInt64(value any) int64 {
	switch number := value.(type) {
	case int64:
		return number
	case int:
		return int64(number)
	case float64:
		return int64(number)
	}
	return 0
}
