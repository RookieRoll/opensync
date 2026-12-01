package sync

import (
	"context"
	"sort"
	"strings"
)

type retryMoveKey struct {
	run, original   int64
	directory, name string
}

// Retry re-runs the failed items of a task. Only the items handed in are
// touched: the job is re-validated for each one, the source is re-read, and a
// successful retry clears the failure. A retry never scans a whole tree and
// never removes the directory a moved file left behind.
func (r *Runner) Retry(ctx context.Context, task Task, items []Item) (Result, error) {
	job, err := r.validatedJob()
	if err != nil {
		return Result{TaskID: task.TaskID, Status: TaskFailed}, err
	}
	r.Job = job
	state := r.newRun(task)
	state.retrying = true
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	for _, item := range items {
		if ctx.Err() != nil || state.stopped() {
			continue
		}
		state.retryItem(ctx, item)
	}
	state.finish()
	return state.result(), state.reportErr
}

// retryItem validates and re-executes one failed record. Its outcome is the
// record it reports, tagged with the id of the row that was retried, so the
// caller can close that row.
func (r *run) retryItem(ctx context.Context, item Item) {
	start := r.mark()
	if err := r.retryFile(ctx, item, start); err != nil {
		// A rejected retry still records one failed item.
		typed := storeReasonOf(err)
		r.record(Item{SrcPath: item.SrcPath, DstPath: item.DstPath, FileName: item.FileName,
			FileSize: item.FileSize, Type: item.Type, Status: StatusFailed,
			Reason: typed, ErrMsg: text(message(err))})
	}
	r.tagRecords(start, item.ID)
}

// storeReasonOf keeps a typed failure, or wraps a plain error in one.
func storeReasonOf(err error) *Error {
	if _, typed := reason(err); typed != nil {
		return typed
	}
	return &Error{Code: CodeScanError, Params: []string{err.Error()}}
}

// tagRecords attaches the retried row id to the records one retry produced.
func (r *run) tagRecords(mark int, id int64) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for index := mark; index < len(r.items); index++ {
		r.items[index].ID = id
	}
}

// retryFile mirrors the frozen FileRetryTask.retryFile guards: the record must
// still describe a file of this job, still be allowed by its filters, and still
// exist at the source with the same version.
func (r *run) retryFile(ctx context.Context, item Item, start int) error {
	job := r.runner.Job
	name, operation := item.Name(), item.Type
	srcRoot := NormalizeRoot(job.SrcPath)
	dstRoots := make([]string, 0, len(job.DstPaths))
	for _, destination := range job.DstPaths {
		dstRoots = append(dstRoots, NormalizeRoot(destination))
	}
	if err := ValidatePaths(srcRoot, dstRoots); err != nil {
		return err
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return Errorf(CodeFileRetryInvalidName)
	}
	var relative string
	if operation == TypeDelete {
		matches := make([]string, 0, 1)
		for _, root := range dstRoots {
			if strings.HasPrefix(item.TargetDir(), root) {
				matches = append(matches, root)
			}
		}
		if job.Method != MethodFullSync || len(matches) != 1 {
			return Errorf(CodeFileRetryDeleteNotAllow)
		}
		relative = item.TargetDir()[len(matches[0]):] + name
	} else {
		if !strings.HasPrefix(item.SourceDir(), srcRoot) || operation != expectedType(job.Method) {
			return Errorf(CodeFileRetrySourceChanged)
		}
		relative = item.SourceDir()[len(srcRoot):] + name
	}
	parts := strings.Split(relative, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.Contains(part, "\\") {
			return Errorf(CodeFileRetryInvalidPath)
		}
	}
	if !job.Exclude.Empty() {
		for index := 1; index < len(parts); index++ {
			if job.Exclude.MatchFile(strings.Join(parts[:index], "/") + "/") {
				return Errorf(CodeFileRetryExcluded)
			}
		}
		if job.Exclude.MatchFile(relative) {
			return Errorf(CodeFileRetryExcluded)
		}
	}
	destinations := make([]string, 0, len(dstRoots))
	for _, root := range dstRoots {
		directory, _ := EntryLocation(root, relative)
		destinations = append(destinations, directory)
	}
	if item.Type != TypeMove || item.DstPath != nil {
		matched := false
		for _, directory := range destinations {
			if directory == NormalizeRoot(item.TargetDir()) {
				matched = true
			}
		}
		if !matched {
			return Errorf(CodeFileRetryWrongDst)
		}
	}
	if operation == TypeDelete {
		return r.retryDelete(ctx, srcRoot, parts, item)
	}
	src := item.SourceDir()
	moveKey := retryMoveKey{r.taskID, item.TaskID, src, name}
	if operation == TypeMove && r.runner.retryMoves[moveKey] {
		return nil
	}
	entry, err := r.freshFileDetail(ctx, NormalizeRoot(src), name)
	if err != nil {
		return err
	}
	if entry == nil || entry.IsDir || !job.FileSizeAllowed(entry.SizeOrZero()) {
		return Errorf(CodeFileRetrySourceMissing)
	}
	entry.Path = relative
	r.sourceSnapshot[relative] = *entry
	r.sourceAttempted = true
	targets := destinations
	if operation != TypeMove {
		targets = []string{NormalizeRoot(item.TargetDir())}
	} else {
		// A move refuses an existing destination name, so the retry does too.
		for _, directory := range targets {
			existing, err := r.freshFileDetail(ctx, NormalizeRoot(directory), name)
			if err != nil {
				return err
			}
			if existing != nil {
				return Errorf(CodeMoveTargetExists, NormalizeRoot(directory)+name)
			}
		}
	}
	for _, directory := range targets {
		r.queue(*entry, NormalizeRoot(src), NormalizeRoot(directory), name, false)
	}
	r.execute(ctx)
	if operation == TypeMove {
		r.finalizeMove(ctx)
	}
	if failed, ok := r.failureSince(start); ok {
		return errorsForRecord(failed)
	}
	if operation == TypeMove && !r.stopped() && ctx.Err() == nil && r.reportErr == nil {
		if r.runner.retryMoves == nil {
			r.runner.retryMoves = make(map[retryMoveKey]bool)
		}
		r.runner.retryMoves[moveKey] = true
	}
	return nil
}

// Recheck both sides before applying a deletion recorded by a previous run.
func (r *run) retryDelete(ctx context.Context, root string, parts []string, item Item) error {
	dir := root
	for i, part := range parts {
		rows, err := r.runner.Client.FileListDetail(ctx, dir, 0, 0, nil, root)
		if err != nil {
			return err
		}
		if i == 0 {
			nonEmpty := false
			for name := range rows {
				if !r.runner.Job.Exclude.MatchFile(name) {
					nonEmpty = true
					break
				}
			}
			if !nonEmpty {
				return Errorf(CodeSourceEmptyProtect, root, item.TargetDir())
			}
		}
		if child, ok := rows[part+"/"]; ok && child.IsDir && i+1 < len(parts) {
			dir += part + "/"
			continue
		}
		for name := range rows {
			if strings.EqualFold(strings.TrimSuffix(name, "/"), part) {
				return Errorf("file_retry_source_conflict")
			}
		}
		break
	}
	name := item.Name()
	rows, err := r.runner.Client.FileListDetail(ctx, item.TargetDir(), 0, 0, nil, item.TargetDir())
	if err != nil {
		return err
	}
	for key, detail := range rows {
		if !strings.EqualFold(strings.TrimSuffix(key, "/"), name) {
			continue
		}
		if detail.IsDir {
			return Errorf("file_retry_target_directory")
		}
		if key != name || item.FileSize == nil || detail.Size == nil || *detail.Size != *item.FileSize || !r.runner.Job.FileSizeAllowed(*detail.Size) {
			return Errorf("file_retry_target_size_changed")
		}
		return r.deleteEntry(ctx, item.TargetDir(), name, item.FileSize)
	}
	item.Status = StatusSuccess
	item.ErrMsg = nil
	item.Reason = nil
	r.record(item)
	return nil
}

func expectedType(method int) int {
	if method == MethodMove {
		return TypeMove
	}
	return TypeCopy
}

// mark returns the current record count, so one retry can look at its own records.
func (r *run) mark() int {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return len(r.items)
}

// failureSince reports the first failed record added after mark.
func (r *run) failureSince(mark int) (Item, bool) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for index := mark; index < len(r.items); index++ {
		if r.items[index].Status == StatusFailed {
			return *r.items[index], true
		}
	}
	return Item{}, false
}

func errorsForRecord(item Item) error {
	if item.Reason != nil {
		return item.Reason
	}
	if item.ErrMsg != nil {
		return &Error{Code: CodeScanError, Params: []string{*item.ErrMsg}}
	}
	return Errorf(CodeScanError, "retry")
}
