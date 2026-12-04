package sync

import (
	"context"
	"errors"
	"sort"
	"strings"
	gosync "sync"
	"time"

	"opensync/internal/engine"
)

// Runner is the synchronization body of one job. It scans, plans and transfers;
// it never writes a task row. The job layer owns the run: it passes the quota,
// the cancel context, the report callback and the snapshot reader through Task,
// and persists what the run reports and returns.
//
// The type is directly usable behind the job layer SyncRunner seam: its adapter
// maps that ticket onto Task and the Item/Result values back.
type Runner struct {
	retryMoves map[retryMoveKey]bool
	Job        Job
	Client     engine.Client
	Cache      *DirectoryCache
}

// Task is the caller-owned context of one run, the fields the job layer ticket
// carries.
//
// Report persists one finished item and is the only write a run performs; it must
// be one short transaction, because a run never holds a database write. Snapshot
// returns the committed source view the incremental plan diffs against.
// Concurrency is the transfer quota the caller grants, Timeout the frozen
// server.timeout (0 disables it), Now and Logf exist so a test can drive the clock
// and the log.
type Task struct {
	Progress     func(Item)
	Checkpoint   func([]Entry) error
	ScanFinished func()
	TaskID       int64
	Concurrency  int
	AcquireCopy  func(context.Context, string) (func(), error)
	Timeout      time.Duration
	PollInterval time.Duration
	Now          func() time.Time
	Logf         func(format string, args ...any)
	Report       func(Item) error
	Snapshot     func() (Snapshot, error)
}

// Result is what one run produced. The job layer derives the task status from
// Status, records Items, and commits SourceEntries as the new source view when
// SourceScanComplete is true.
type Result struct {
	TaskID             int64
	Status             int
	Counts             Counts
	Items              []Item
	SourceScanComplete bool
	SourceEntries      []Entry
	FullScan           bool
	Moved              bool
}

// queued is one file waiting for a transfer slot.
type queued struct {
	verifyAfterError bool
	entry            Entry
	src              string
	dst              string
	name             string
	item             *Item
}

// run is the mutable state of one execution.
type run struct {
	runner *Runner
	taskID int64
	start  time.Time

	mutex     gosync.Mutex
	items     []*Item
	pending   []queued
	delivered map[string]map[string]bool
	reportErr error
	scanDone  bool
	task      Task
	breakNow  bool
	retrying  bool
	timedOut  bool

	fatal              *Error
	targetRootFailures int
	targetRootError    *Error

	sourceAttempted bool
	sourceFailed    bool
	sourceSnapshot  map[string]Entry
	previous        map[string]Entry
	incremental     bool
	fullCompare     bool
}

func (r *Runner) newRun(task Task) *run {
	if task.Now == nil {
		task.Now = time.Now
	}
	if task.PollInterval <= 0 {
		task.PollInterval = 50 * time.Millisecond
	}
	if task.Concurrency <= 0 {
		task.Concurrency = 1
	}
	return &run{
		runner:         r,
		task:           task,
		taskID:         task.TaskID,
		start:          task.Now(),
		sourceSnapshot: map[string]Entry{},
	}
}

// Run scans, plans and transfers one task. It returns the recorded items and the
// final task status. A cancelled context ends the run with the partial records
// already reported, never with a half-applied source view.
func (r *Runner) Run(ctx context.Context, task Task) (Result, error) {
	job, err := r.validatedJob()
	if err != nil {
		return Result{TaskID: task.TaskID, Status: TaskFailed}, err
	}
	r.Job = job
	state := r.newRun(task)
	if err := state.plan(ctx); err != nil {
		state.recordRootFailure(errorFor(CodeScanError, "src", err.Error()), true)
	}
	if task.ScanFinished != nil {
		task.ScanFinished()
	}
	state.execute(ctx)
	state.finalizeMove(ctx)
	state.finish()
	return state.result(), state.reportErr
}

func (r *run) now() time.Time { return r.task.Now() }

func (r *run) logf(format string, args ...any) {
	if r.task.Logf != nil {
		r.task.Logf(format, args...)
	}
}

// stopped reports a cancelled or timed-out run.
func (r *run) stopped() bool {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.stoppedLocked()
}

func (r *run) stoppedLocked() bool {
	if r.breakNow {
		return true
	}
	if timeout := r.task.Timeout; timeout > 0 && r.now().Sub(r.start) >= timeout {
		r.timedOut = true
		r.breakNow = true
		return true
	}
	return false
}

// cancel marks the run cancelled; the execute loop stops before the next file.
func (r *run) cancel() {
	r.mutex.Lock()
	r.breakNow = true
	r.mutex.Unlock()
}

// record appends one finished item and hands it to the caller. This is the only
// write a run performs, and it happens after the operation it describes ended.
func (r *run) record(item Item) {
	item.TaskID = r.taskID
	if item.CreateTime == 0 {
		item.CreateTime = r.now().Unix()
	}
	r.mutex.Lock()
	r.items = append(r.items, &item)
	r.mutex.Unlock()
	r.report(item)
}

func (r *run) progress(item Item) {
	if r.task.Progress != nil {
		r.task.Progress(item)
	}
}

// report passes one finished record to the caller callback.
func (r *run) report(item Item) {
	if r.task.Report == nil {
		return
	}
	if err := r.task.Report(item); err != nil {
		r.mutex.Lock()
		if r.reportErr == nil {
			r.reportErr = err
		}
		r.mutex.Unlock()
		r.logf("sync: reporting %s failed: %v", item.Name(), err)
	}
}

// item builds a copy or move record for one file.
func (r *run) item(srcDir, dstDir, name string, entry Entry, kind int) Item {
	size := entry.SizeOrZero()
	return Item{SrcPath: text(NormalizeRoot(srcDir)), DstPath: text(NormalizeRoot(dstDir)), FileName: text(name),
		FileSize: number(size), Type: kind, Status: StatusSuccess}
}

// queue adds one file to the transfer queue.
func (r *run) queue(entry Entry, srcDir, dstDir, name string, verifyAfterError bool) {
	kind := TypeCopy
	if r.runner.Job.Method == MethodMove {
		kind = TypeMove
	}
	record := r.item(srcDir, dstDir, name, entry, kind)
	record.Status = StatusWaiting
	record.TaskID = r.taskID
	record.CreateTime = r.now().Unix()
	r.mutex.Lock()
	r.items = append(r.items, &record)
	r.pending = append(r.pending, queued{verifyAfterError: verifyAfterError && kind == TypeCopy, entry: entry, src: NormalizeRoot(srcDir), dst: NormalizeRoot(dstDir), name: name, item: &record})
	r.mutex.Unlock()
	r.progress(record)
}

// recordRootFailure keeps the reason a whole source or target root failed; the
// task then ends failed rather than partially successful.
func (r *run) recordRootFailure(typed *Error, source bool) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if source {
		if r.fatal == nil {
			r.fatal = typed
		}
		return
	}
	r.targetRootFailures++
	if r.targetRootError == nil {
		r.targetRootError = typed
	}
}

// execute runs the queued transfers with the caller's quota.
func (r *run) execute(ctx context.Context) {
	r.mutex.Lock()
	queue := make([]queued, len(r.pending))
	copy(queue, r.pending)
	r.pending = r.pending[:0]
	r.mutex.Unlock()
	if len(queue) == 0 {
		r.mutex.Lock()
		r.scanDone = true
		r.mutex.Unlock()
		return
	}
	waitCtx := ctx
	if r.task.AcquireCopy != nil && r.task.Timeout > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, r.task.Timeout-r.now().Sub(r.start))
		defer cancel()
	}
	quota := make(chan struct{}, r.task.Concurrency)
	var group gosync.WaitGroup
	for _, job := range queue {
		if ctx.Err() != nil || r.stopped() {
			r.cancelled(job)
			continue
		}
		var release func()
		if r.task.AcquireCopy != nil {
			var err error
			release, err = r.task.AcquireCopy(waitCtx, job.dst)
			if err != nil {
				if waitCtx.Err() != nil {
					if ctx.Err() == nil && waitCtx.Err() == context.DeadlineExceeded {
						r.mutex.Lock()
						r.timedOut = true
						r.breakNow = true
						r.mutex.Unlock()
					}
					r.cancelled(job)
				} else {
					r.fail(job.item, err)
				}
				continue
			}
		} else {
			quota <- struct{}{}
			release = func() { <-quota }
		}
		group.Add(1)
		go func(job queued) {
			defer group.Done()
			defer release()
			if r.stopped() || ctx.Err() != nil {
				r.cancelled(job)
				return
			}
			r.transfer(ctx, job)
		}(job)
	}
	group.Wait()
	r.mutex.Lock()
	r.scanDone = true
	r.mutex.Unlock()
}

func (r *run) cancelled(job queued) {
	job.item.Status = StatusCancelled
	job.item.Progress = 0
	job.item.Reason = errorFor(CodeCopyInterrupted)
	job.item.ErrMsg = text(message(job.item.Reason))
	r.report(*job.item)
}

// transfer submits one copy and follows the engine task to its end.
func (r *run) transfer(ctx context.Context, job queued) {
	job.item.Status = StatusRunning
	r.progress(*job.item)
	openlistID, err := r.runner.Client.CopyFile(ctx, job.src, job.dst, job.name)
	if err != nil {
		r.fail(job.item, err)
		return
	}
	if openlistID != "" {
		job.item.OpenListTaskID = text(openlistID)
	}
	if openlistID == "" {
		// A backend that copies synchronously reports no task id.
		job.item.Status = StatusSuccess
		job.item.Progress = 100
		r.afterCopy(ctx, job)
		return
	}
	r.follow(ctx, job, openlistID)
}

// follow polls the engine task. Cancelling the run cancels the task and waits for
// its terminal state, so no half-written destination is left behind.
func (r *run) follow(ctx context.Context, job queued, openlistID string) {
	failures := 0
	for {
		if r.stopped() || ctx.Err() != nil || r.cancelledByContext(ctx) {
			r.abandon(ctx, job, openlistID)
			return
		}
		info, err := r.runner.Client.TaskInfo(ctx, openlistID)
		if err != nil {
			failures++
			if failures < 3 && ctx.Err() == nil {
				r.sleep(ctx)
				continue
			}
			_ = r.runner.Client.CopyTaskCancel(context.WithoutCancel(ctx), openlistID)
			r.fail(job.item, err)
			return
		}
		job.item.Progress = info.Progress
		r.progress(*job.item)
		switch info.State {
		case engine.TaskSucceeded:
			job.item.RapidUpload = info.RapidUpload
			job.item.Status = StatusSuccess
			job.item.Progress = 100
			_ = r.runner.Client.CopyTaskDelete(context.WithoutCancel(ctx), openlistID)
			r.afterCopy(ctx, job)
			return
		case engine.TaskCancelled:
			r.cancelled(job)
			return
		case engine.TaskFailed:
			_ = r.runner.Client.CopyTaskDelete(context.WithoutCancel(ctx), openlistID)
			message := info.Error
			if message == "" {
				message = info.Status
			}
			if job.verifyAfterError && !r.internalClient() && ctx.Err() == nil && !r.stopped() {
				detail, verifyErr := r.freshFileDetail(ctx, job.dst, job.name)
				if verifyErr == nil && detail != nil && !detail.IsDir && detail.Size != nil && job.entry.Size != nil && *detail.Size == *job.entry.Size && !hashesDiffer(job.entry.ContentHashes, detail.ContentHashes) {
					job.item.Reason = Errorf("copy_verified_after_engine_error", message)
					job.item.ErrMsg = text(message)
					job.item.Status = StatusSuccess
					job.item.Progress = 100
					r.afterCopy(ctx, job)
					return
				}
			}
			r.fail(job.item, errors.New(message))
			return
		}
		r.sleep(ctx)
	}
}

func (r *run) cancelledByContext(ctx context.Context) bool { return ctx.Err() != nil }

// abandon stops an engine task and waits until it is no longer running.
func (r *run) abandon(ctx context.Context, job queued, openlistID string) {
	live := context.WithoutCancel(ctx)
	_ = r.runner.Client.CopyTaskCancel(live, openlistID)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		info, err := r.runner.Client.TaskInfo(live, openlistID)
		if err != nil || info.State == engine.TaskSucceeded || info.State == engine.TaskCancelled || info.State == engine.TaskFailed {
			break
		}
		time.Sleep(r.task.PollInterval)
	}
	_ = r.runner.Client.CopyTaskDelete(live, openlistID)
	r.cancelled(job)
}

func (r *run) sleep(ctx context.Context) {
	timer := time.NewTimer(r.task.PollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (r *run) fail(item *Item, err error) {
	item.Status = StatusFailed
	item.Progress = 0
	msg, typed := reason(err)
	item.Reason = typed
	if typed == nil {
		item.Reason = &Error{Code: CodeScanError, Params: []string{msg}}
	}
	item.ErrMsg = text(msg)
	r.report(*item)
}

// afterCopy tells the cache the target gained a file.
func (r *run) afterCopy(ctx context.Context, job queued) {
	r.invalidate(ctx, job.dst+job.name, "file", job.entry.Size)
	r.report(*job.item)
	r.checkpoint(job.entry, job.dst)
}

// finish persists the records and the final status.
// finish settles the run: an item still queued when the run stopped becomes a
// cancelled record, so the caller sees every file the run knew about.
func (r *run) finish() {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.scanDone = true
	for _, item := range r.items {
		if item.Status == StatusRunning || item.Status == StatusWaiting {
			item.Status = StatusCancelled
			item.Reason = errorFor(CodeCopyInterrupted)
			item.ErrMsg = text(message(item.Reason))
		}
	}
}

// statusLocked applies the frozen status ladder.
func (r *run) statusLocked(items []Item) int {
	failures := 0
	for _, item := range items {
		if item.Status != StatusSuccess {
			failures++
		}
	}
	switch {
	case r.timedOut:
		return TaskTimeout
	case r.breakNow:
		return TaskAborted
	case r.fatal != nil:
		return TaskFailed
	case r.targetRootFailures >= len(r.runner.Job.DstPaths) && len(r.runner.Job.DstPaths) > 0:
		return TaskFailed
	case failures > 0:
		return TaskPartial
	}
	return TaskSuccess
}

// result assembles what the caller persists: the records, the final status, and
// the source view it may commit. A move keeps only the directories and the
// size-filtered files, because the delivered files left the source.
func (r *run) result() Result {
	r.mutex.Lock()
	items := make([]Item, 0, len(r.items))
	for _, item := range r.items {
		items = append(items, *item)
	}
	status := r.statusLocked(items)
	r.mutex.Unlock()
	entries := make([]Entry, 0, len(r.sourceSnapshot))
	if status == TaskSuccess && r.sourceAttempted && !r.sourceFailed {
		entries = r.sourceEntries()
	}
	return Result{TaskID: r.taskID, Status: status, Counts: Count(items), Items: items,
		SourceScanComplete: r.sourceAttempted && !r.sourceFailed, SourceEntries: entries,
		FullScan: r.fullCompare, Moved: r.runner.Job.Method == MethodMove}
}

// sourceEntries is the committed view after a fully successful run.
func (r *run) sourceEntries() []Entry {
	entries := make([]Entry, 0, len(r.sourceSnapshot))
	for _, entry := range r.sourceSnapshot {
		if r.runner.Job.Method == MethodMove && !entry.IsDir && r.runner.Job.FileSizeAllowed(entry.SizeOrZero()) {
			continue
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries
}

// Progress is the counters view the task API reports.
type Progress struct {
	ScanFinished bool
	Counts       Counts
}

// Progress snapshots the live counters.
func (r *run) Progress() Progress {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	items := make([]Item, 0, len(r.items))
	for _, item := range r.items {
		items = append(items, *item)
	}
	return Progress{ScanFinished: r.scanDone, Counts: Count(items)}
}

// Count summarises items by status, the frozen getCurrent num/size maps.
func Count(items []Item) Counts {
	out := Counts{}
	for _, item := range items {
		size := itemSize(item)
		switch item.Status {
		case StatusWaiting:
			out.Wait++
			out.BytesWait += size
		case StatusRunning:
			out.Running++
			out.BytesRunning += size
		case StatusSuccess:
			out.Success++
			out.BytesSuccess += size
		case StatusFailed:
			out.Fail++
			out.BytesFail += size
		default:
			out.Other++
			out.BytesOther += size
		}
	}
	return out
}

// freshFileDetail re-reads one entry from a target directory.
func (r *run) freshFileDetail(ctx context.Context, directory, name string) (*Entry, error) {
	detail, err := r.runner.Client.FileDetail(ctx, directory, name)
	if err == nil {
		if detail == nil {
			return nil, nil
		}
		entry := Entry{Path: name, IsDir: detail.IsDir, Fingerprint: detail.Fingerprint,
			ContentHashes: normalizeHashes(detail.ContentHashes)}
		if !detail.IsDir && detail.Size != nil {
			size := *detail.Size
			entry.Size = &size
		}
		return &entry, nil
	}
	if errors.Is(err, errNotFound) || errors.Is(err, errNotExist) {
		return nil, nil
	}
	return nil, err
}

// verifyTargetCopies re-reads every target right before a source file may be
// deleted. Any mismatch keeps the source.
func (r *run) verifyTargetCopies(ctx context.Context, destinations []string, name string, source Entry) error {
	size := source.SizeOrZero()
	for _, directory := range destinations {
		detail, err := r.freshFileDetail(ctx, NormalizeRoot(directory), name)
		if err != nil {
			return errorFor(CodeMoveTargetVerifyFailed, NormalizeRoot(directory)+name, err.Error())
		}
		if detail == nil || detail.IsDir || detail.SizeOrZero() != size {
			found := "-"
			if detail != nil {
				if detail.IsDir {
					found = "dir"
				} else {
					found = itoa(detail.SizeOrZero())
				}
			}
			return errorFor(CodeMoveTargetVerifyFailed, NormalizeRoot(directory)+name,
				codeMessage(CodeMoveTargetSizeMismatch, itoa(size), found))
		}
		if compareHashesDiffer(source.ContentHashes, detail.ContentHashes, r.internalClient()) {
			return errorFor(CodeMoveTargetHashMismatch, NormalizeRoot(directory)+name)
		}
	}
	return nil
}

func codeMessage(code string, params ...string) string { return message(errorFor(code, params...)) }

func itoa(value int64) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 20)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

// deleteEntry removes one file or directory from a target and records it.
func (r *run) deleteEntry(ctx context.Context, directory, name string, size *int64) error {
	if r.stopped() {
		return nil
	}
	isPath := strings.HasSuffix(name, "/")
	item := Item{TaskID: r.taskID, DstPath: text(NormalizeRoot(directory)), FileName: text(name), IsPath: isPath,
		Type: TypeDelete, Status: StatusSuccess}
	if !isPath {
		item.FileSize = size
	}
	if err := r.runner.Client.DeleteFile(ctx, directory, []string{strings.TrimSuffix(name, "/")}); err != nil {
		if cancelled(err) {
			return nil
		}
		item.Status = StatusFailed
		item.Reason = &Error{Code: CodeScanError, Params: []string{"dst", err.Error()}}
		item.ErrMsg = text(err.Error())
		r.record(item)
		return err
	}
	r.invalidate(ctx, directory+name, "delete", nil)
	r.record(item)
	return nil
}

// notFound markers some clients return as plain errors.
var (
	errNotFound = errors.New("not found")
	errNotExist = errors.New("no such file")
)
