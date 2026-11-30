package sync

import (
	"context"
	"errors"
	"sort"
	"strings"
	gosync "sync"
	"time"

	"taosync/internal/engine"
)

// Runner executes one job with the caller's quota and cancellation context.
//
// The job layer owns the concurrency quota and the cancel context (the
// architecture table puts both there), so this type never creates goroutine
// pools of its own beyond the queue it is given.
type Runner struct {
	Job         Job
	Client      engine.Client
	Store       Store
	Cache       *DirectoryCache
	Concurrency int
	// Timeout aborts a run that exceeds the configured task timeout; 0 disables it.
	Timeout time.Duration
	// PollInterval is the wait between two engine task queries.
	PollInterval time.Duration
	Now          func() time.Time
	Logf         func(format string, args ...any)
}

// Result summarises one run.
type Result struct {
	TaskID int64
	Status int
	Counts Counts
	Items  []Item
}

// queued is one file waiting for a transfer slot.
type queued struct {
	entry Entry
	src   string
	dst   string
	name  string
	item  *Item
}

// run is the mutable state of one execution.
type run struct {
	runner *Runner
	taskID int64
	start  time.Time

	mutex     gosync.Mutex
	items     []*Item
	pending   []queued
	firstSync *time.Time
	scanDone  bool
	breakNow  bool
	retrying  bool
	timedOut  bool

	fatal              *Error
	targetRootFailures int
	targetRootError    *Error

	sourceAttempted  bool
	sourceFailed     bool
	sourceSnapshot   map[string]Entry
	previous         map[string]Entry
	snapshotIdentity string
	incremental      bool
	fullCompare      bool
	delivered        map[string]map[string]struct{}
}

func (r *Runner) newRun(taskID int64) *run {
	if r.Now == nil {
		r.Now = time.Now
	}
	if r.PollInterval <= 0 {
		r.PollInterval = 50 * time.Millisecond
	}
	if r.Concurrency <= 0 {
		r.Concurrency = 1
	}
	return &run{
		runner:         r,
		taskID:         taskID,
		start:          r.nowValue(),
		sourceSnapshot: map[string]Entry{},
		delivered:      map[string]map[string]struct{}{},
	}
}

func (r *Runner) nowValue() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Run scans, plans, transfers and records one task. It returns the recorded
// items and the final task status. A cancelled context ends the run with the
// partial records already written, never with a half-applied snapshot.
func (r *Runner) Run(ctx context.Context, taskID int64) (Result, error) {
	job, err := r.Job.validate()
	if err != nil {
		return Result{TaskID: taskID, Status: TaskFailed}, err
	}
	r.Job = job
	state := r.newRun(taskID)
	if err := state.plan(ctx); err != nil {
		state.recordRootFailure(errorFor(CodeScanError, "src", err.Error()), true)
	}
	state.execute(ctx)
	state.finalizeMove(ctx)
	return state.finish(ctx), nil
}

func (r *run) now() time.Time { return r.runner.nowValue() }

func (r *run) logf(format string, args ...any) {
	if r.runner.Logf != nil {
		r.runner.Logf(format, args...)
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
	if timeout := r.runner.Timeout; timeout > 0 && r.now().Sub(r.start) >= timeout {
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

// record appends one item record.
func (r *run) record(item Item) {
	item.TaskID = r.taskID
	if item.CreateTime == 0 {
		item.CreateTime = r.now().Unix()
	}
	r.mutex.Lock()
	r.items = append(r.items, &item)
	r.mutex.Unlock()
}

// item builds a copy or move record for one file.
func (r *run) item(srcDir, dstDir, name string, entry Entry, kind int) Item {
	size := entry.SizeOrZero()
	return Item{SrcPath: text(NormalizeRoot(srcDir)), DstPath: text(NormalizeRoot(dstDir)), FileName: text(name),
		FileSize: number(size), Type: kind, Status: StatusSuccess}
}

// queue adds one file to the transfer queue.
func (r *run) queue(entry Entry, srcDir, dstDir, name string) {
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
	r.pending = append(r.pending, queued{entry: entry, src: NormalizeRoot(srcDir), dst: NormalizeRoot(dstDir), name: name, item: &record})
	r.mutex.Unlock()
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

// markDelivered remembers that one target holds the current source version.
func (r *run) markDelivered(relative, dstDir string) {
	if r.runner.Job.SourceMode != 1 {
		return
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	targets := r.delivered[relative]
	if targets == nil {
		targets = map[string]struct{}{}
		r.delivered[relative] = targets
	}
	targets[NormalizeRoot(dstDir)] = struct{}{}
}

// checkpoint advances one source file once every configured target holds it.
// It is one short write; no transfer is in flight while it runs.
func (r *run) checkpoint(ctx context.Context, entry Entry, dstDir string) {
	if r.runner.Job.SourceMode != 1 {
		return
	}
	r.markDelivered(entry.Path, dstDir)
	r.mutex.Lock()
	targets := len(r.delivered[entry.Path])
	if r.firstSync == nil {
		value := r.now()
		r.firstSync = &value
	}
	r.mutex.Unlock()
	if targets < len(r.runner.Job.DstPaths) {
		return
	}
	directories := make([]Entry, 0, 4)
	for parent := entry.Path; ; {
		cut := strings.LastIndex(parent, "/")
		if cut < 0 {
			break
		}
		parent = parent[:cut]
		if dir, ok := r.sourceSnapshot[parent]; ok && dir.IsDir {
			directories = append(directories, dir)
		}
	}
	if err := r.runner.Store.CheckpointSourceFile(ctx, r.runner.Job.ID, entry, r.snapshotIdentity, directories); err != nil {
		typed := errorFor(CodeScanError, "snapshot", err.Error())
		r.record(Item{SrcPath: text(NormalizeRoot(dstDir)), IsPath: true, Type: TypeCopy, Status: StatusFailed,
			Reason: typed, ErrMsg: text(message(typed))})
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
	quota := make(chan struct{}, r.runner.Concurrency)
	var group gosync.WaitGroup
	for _, job := range queue {
		if ctx.Err() != nil || r.stopped() {
			r.cancelled(job)
			continue
		}
		quota <- struct{}{}
		group.Add(1)
		go func(job queued) {
			defer func() { <-quota; group.Done() }()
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
}

// transfer submits one copy and follows the engine task to its end.
func (r *run) transfer(ctx context.Context, job queued) {
	job.item.Status = StatusRunning
	if first := r.firstSyncLocked(); first == nil {
		now := r.now()
		r.mutex.Lock()
		if r.firstSync == nil {
			r.firstSync = &now
		}
		r.mutex.Unlock()
	}
	alistID, err := r.runner.Client.CopyFile(ctx, job.src, job.dst, job.name)
	if err != nil {
		r.fail(job.item, err)
		return
	}
	if alistID != "" {
		job.item.AlistTaskID = text(alistID)
	}
	if alistID == "" {
		// A backend that copies synchronously reports no task id.
		job.item.Status = StatusSuccess
		job.item.Progress = 1
		r.afterCopy(ctx, job)
		return
	}
	r.follow(ctx, job, alistID)
}

func (r *run) firstSyncLocked() *time.Time {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.firstSync
}

// follow polls the engine task. Cancelling the run cancels the task and waits for
// its terminal state, so no half-written destination is left behind.
func (r *run) follow(ctx context.Context, job queued, alistID string) {
	failures := 0
	for {
		if r.stopped() || ctx.Err() != nil || r.cancelledByContext(ctx) {
			r.abandon(ctx, job, alistID)
			return
		}
		info, err := r.runner.Client.TaskInfo(ctx, alistID)
		if err != nil {
			failures++
			if failures < 3 && ctx.Err() == nil {
				r.sleep(ctx)
				continue
			}
			_ = r.runner.Client.CopyTaskCancel(context.WithoutCancel(ctx), alistID)
			r.fail(job.item, err)
			return
		}
		job.item.Progress = info.Progress
		switch info.State {
		case engine.TaskSucceeded:
			job.item.Status = StatusSuccess
			job.item.Progress = 1
			_ = r.runner.Client.CopyTaskDelete(context.WithoutCancel(ctx), alistID)
			r.afterCopy(ctx, job)
			return
		case engine.TaskCancelled:
			r.cancelled(job)
			return
		case engine.TaskFailed:
			_ = r.runner.Client.CopyTaskDelete(context.WithoutCancel(ctx), alistID)
			message := info.Error
			if message == "" {
				message = info.Status
			}
			r.fail(job.item, errors.New(message))
			return
		}
		r.sleep(ctx)
	}
}

func (r *run) cancelledByContext(ctx context.Context) bool { return ctx.Err() != nil }

// abandon stops an engine task and waits until it is no longer running.
func (r *run) abandon(ctx context.Context, job queued, alistID string) {
	live := context.WithoutCancel(ctx)
	_ = r.runner.Client.CopyTaskCancel(live, alistID)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		info, err := r.runner.Client.TaskInfo(live, alistID)
		if err != nil || info.State == engine.TaskSucceeded || info.State == engine.TaskCancelled || info.State == engine.TaskFailed {
			break
		}
		time.Sleep(r.runner.PollInterval)
	}
	_ = r.runner.Client.CopyTaskDelete(live, alistID)
	r.cancelled(job)
}

func (r *run) sleep(ctx context.Context) {
	timer := time.NewTimer(r.runner.PollInterval)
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
}

// afterCopy records a delivered file and advances the snapshot when every
// target already holds it.
func (r *run) afterCopy(ctx context.Context, job queued) {
	r.invalidate(ctx, job.dst+job.name, "file", job.entry.Size)
	r.markDelivered(job.entry.Path, job.dst)
	r.checkpoint(ctx, job.entry, job.dst)
}

// finish persists the records and the final status.
func (r *run) finish(ctx context.Context) Result {
	r.mutex.Lock()
	r.scanDone = true
	items := make([]Item, 0, len(r.items))
	for _, item := range r.items {
		if item.Status == StatusRunning || item.Status == StatusWaiting {
			item.Status = StatusCancelled
		}
		items = append(items, *item)
	}
	status := r.statusLocked(items)
	fatal := r.fatal
	r.mutex.Unlock()
	counts := Count(items)
	if len(items) > 0 {
		_ = r.runner.Store.AddTaskItems(ctx, items)
	}
	if status == TaskSuccess && r.sourceAttempted && !r.sourceFailed {
		r.commitSnapshot(ctx)
	}
	var errMsg *string
	if fatal != nil {
		errMsg = text(message(fatal))
	} else if r.timedOut {
		errMsg = text(message(errorFor(CodeTaskTimeoutAbort)))
	}
	_ = r.runner.Store.UpdateTaskStatus(ctx, r.taskID, status, errMsg, counts)
	return Result{TaskID: r.taskID, Status: status, Counts: counts, Items: items}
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

// commitSnapshot replaces the committed source view after a fully successful
// run. A move keeps the directories and the size-filtered files.
func (r *run) commitSnapshot(ctx context.Context) {
	entries := make([]Entry, 0, len(r.sourceSnapshot))
	for _, entry := range r.sourceSnapshot {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	if r.runner.Job.Method == MethodMove {
		kept := entries[:0]
		for _, entry := range entries {
			if entry.IsDir || !r.runner.Job.FileSizeAllowed(entry.SizeOrZero()) {
				kept = append(kept, entry)
			}
		}
		entries = kept
	}
	if err := r.runner.Store.ReplaceSourceSnapshot(ctx, r.runner.Job.ID, entries, r.snapshotIdentity, r.fullCompare); err != nil {
		r.record(Item{SrcPath: text(NormalizeRoot(r.runner.Job.SrcPath)), IsPath: true, Type: TypeCopy,
			Status: StatusFailed, Reason: errorFor(CodeScanError, "snapshot", err.Error()),
			ErrMsg: text(message(errorFor(CodeScanError, "snapshot", err.Error())))})
	}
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
