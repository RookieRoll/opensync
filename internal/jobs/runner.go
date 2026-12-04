package jobs

import (
	"context"
	"errors"
	"sync"

	"opensync/internal/repository"
)

// SyncRunner is the seam to the synchronization body that a later slice
// implements (frozen service/syncJob/jobClient.py: directory scanning, engine
// calls, fingerprint comparison, filters, empty-source protection).
//
// Contract, fixed here so the scheduler and the task lifecycle can be completed
// and tested independently:
//
//   - Run is called once per task, on its own goroutine, never while a database
//     write transaction is open. It must not hold one: a network wait must never
//     block SQLite.
//   - Run reports progress through Progress and finishes by returning a Result.
//     It must return when ctx is cancelled, leaving the partially delivered files
//     in Result.Items so the task can record a partial failure.
//   - Run must not write job/task rows itself. It may only call Report (to record
//     a delivered file) and Snapshot (to read the source snapshot identity); both
//     are supplied so a scan result is never committed against a job that changed
//     while it ran.
//   - Returning an error aborts the task with the frozen status 6 (failed); a
//     partial Result is not an error, it is a partial success (status 3).
//   - Run is responsible for its own concurrency limit for engine transfers. The
//     job-level quota (one run per job) is enforced by this package.
type SyncRunner interface {
	Run(ctx context.Context, task Ticket) (Result, error)
}

// Ticket is everything a run may look at.
type Ticket struct {
	ScanFinished func()
	NextRetry    func() map[string]any
	FinishRetry  func(id, status int64, message, reason *string) error
	Job          repository.Job
	// TaskID is the job_task row this run records into.
	TaskID int64
	// Report commits one delivered file; it is the only way a run may persist
	// progress, and it is transactional per call.
	Report   func(Item) error
	Progress func(Item)
	// Snapshot reads the current source-snapshot identity of the job. A run passes
	// it back through Identity so a concurrent edit cannot be overwritten.
	Snapshot func() (SnapshotIdentity, error)
	// Identity is the snapshot identity captured at the start of this run.
	Identity SnapshotIdentity
	// Now reports the current time, so a run can honour the task timeout without a
	// real clock in tests.
	Now func() int64
}

// SnapshotIdentity is the subset of job columns whose change invalidates a scan
// (jobMapper.SOURCE_SNAPSHOT_FIELDS).
type SnapshotIdentity struct {
	OpenListID  *int64
	SrcPath     string
	DstPath     string
	Method      int64
	Exclude     *string
	MinFileSize *int64
	MaxFileSize *int64
}

// IdentityOf extracts the snapshot identity of a job.
func IdentityOf(job repository.Job) SnapshotIdentity {
	return SnapshotIdentity{
		OpenListID:  job.OpenListID,
		SrcPath:     job.SrcPath,
		DstPath:     job.DstPath,
		Method:      job.Method,
		Exclude:     job.Exclude,
		MinFileSize: job.MinFileSize,
		MaxFileSize: job.MaxFileSize,
	}
}

// Equal compares two identities, treating nil and "unset" distinctly.
func (s SnapshotIdentity) Equal(other SnapshotIdentity) bool {
	return equalIntPtr(s.OpenListID, other.OpenListID) && s.SrcPath == other.SrcPath &&
		s.DstPath == other.DstPath && s.Method == other.Method &&
		equalStringPtr(s.Exclude, other.Exclude) &&
		equalIntPtr(s.MinFileSize, other.MinFileSize) &&
		equalIntPtr(s.MaxFileSize, other.MaxFileSize)
}

func equalIntPtr(left, right *int64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func equalStringPtr(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

// Item is one file operation the run performed or attempted. It maps onto a
// job_task_item row.
type Item struct {
	RetryReason    *string
	SrcPath        string
	DstPath        string
	IsPath         bool
	FileName       string
	FileSize       *int64
	Type           int64
	OpenListTaskID *string
	Status         int64
	Progress       *float64
	ErrMsg         *string
	RapidUpload    bool
}

type ItemKey struct {
	Source, Destination, Name string
	Operation                 int64
}

func (i Item) Key() ItemKey { return ItemKey{i.SrcPath, i.DstPath, i.FileName, i.Type} }

// Result is what one run produced.
type Result struct {
	Status int64
	Items  []Item
	// SourceScanComplete reports whether the run scanned the source completely. A
	// partial scan may not advance the file snapshot.
	SourceScanComplete bool
	// SourceEntries is the source snapshot the run observed, when it was complete.
	SourceEntries []SourceEntry
	// FullScan reports whether the run also compared the whole target (which is
	// what advances fullScanTime).
	FullScan bool
	// Moved reports whether the run was a move-mode run, which needs the extra
	// per-file verification before the source may be deleted.
	Moved bool
}

// SourceEntry is one recorded source-side path.
type SourceEntry = repository.SourceEntry

// Progress is the live view a run may publish for the "current task" endpoint.
type Progress struct {
	mu    sync.RWMutex
	count map[int64][]Item
}

// ErrSyncNotImplemented is returned by the default runner: the synchronization
// body is a later slice, and a job run must report that honestly instead of
// pretending it synchronized anything.
var ErrSyncNotImplemented = errors.New("sync_not_implemented")

// UnimplementedRunner is the default SyncRunner. It fails every run with an
// explicit error so a task ends in the frozen "failed" state with a readable
// reason rather than a fabricated success.
type UnimplementedRunner struct{}

// Run always reports the missing implementation.
func (UnimplementedRunner) Run(ctx context.Context, ticket Ticket) (Result, error) {
	return Result{}, ErrSyncNotImplemented
}
