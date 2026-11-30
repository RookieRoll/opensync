package sync

import (
	"context"
	"path"
	"sort"
	"strings"
	"time"
)

// plan builds the work list of one run.
//
// A job without a committed source view does a full comparison: every source
// directory is listed and matched against the target. A job with a committed
// view runs incrementally from the snapshot diff, until the configured period
// expires and the next run compares everything again; that periodic full pass
// is what repairs a target someone edited by hand.
func (r *run) plan(ctx context.Context) error {
	job := r.runner.Job
	srcRoot := NormalizeRoot(job.SrcPath)
	rootOf := make([]string, len(job.DstPaths))
	for index, destination := range job.DstPaths {
		rootOf[index] = NormalizeRoot(destination)
	}
	if r.task.Snapshot == nil {
		return Errorf(CodeScanError, "snapshot")
	}
	snapshot, err := r.task.Snapshot()
	if err != nil {
		return err
	}
	if snapshot.Initialized || len(snapshot.Entries) > 0 {
		r.previous = indexEntries(snapshot.Entries)
	}
	r.incremental = job.SourceMode == 1 && snapshot.Initialized && !fullScanDue(snapshot, job.FullScanDays, r.now())
	r.fullCompare = !r.incremental
	if r.incremental {
		if err := r.scanSourceTree(ctx, srcRoot, srcRoot); err != nil {
			return nil
		}
		if r.stopped() {
			return nil
		}
		return r.planFromSnapshot(ctx, snapshot.Entries, rootOf)
	}
	for index, root := range rootOf {
		if err := r.compare(ctx, srcRoot, root, root, "", index == 0); err != nil {
			if cancelled(err) || r.stopped() {
				return nil
			}
		}
	}
	return nil
}

// incompleteSource refuses to plan deletions from a source listing that is
// obviously shorter than the committed view recorded for that directory.
//
// A remote listing may be truncated (a page of an unknown total, a backend that
// silently drops entries). The frozen full sync would treat every missing entry as
// a deletion and clear the target; this guard treats such a listing as a failed
// scan instead, exactly like the empty-source protection. Legitimate large
// deletions therefore surface as a failed run until the source view is refreshed.
func (r *run) incompleteSource(srcDir, base string, listed int) bool {
	if r.runner.Job.Method != MethodFullSync {
		return false
	}
	expected, known := r.expectedChildren(base)
	if !known || !shortListing(listed, expected) {
		return false
	}
	typed := &Error{Code: CodeSourceListingIncomplete,
		Params: []string{NormalizeRoot(srcDir), itoa(int64(listed)), itoa(int64(expected))}}
	r.sourceFailed = true
	r.recordRootFailure(typed, true)
	r.record(Item{SrcPath: text(NormalizeRoot(srcDir)), IsPath: true, Type: TypeCopy,
		Status: StatusFailed, Reason: typed, ErrMsg: text(message(typed))})
	return true
}

// shortListing reports a listing that cannot be a complete directory view: it is
// empty while entries were recorded, or it holds less than half of them.
func shortListing(listed, expected int) bool {
	return expected > 0 && (listed == 0 || listed*2 < expected)
}

// expectedChildren counts the entries the committed view recorded directly under
// base ("" for the root, "sub/" for a subdirectory).
func (r *run) expectedChildren(base string) (int, bool) {
	if r.previous == nil {
		return 0, false
	}
	trimmed := strings.TrimSuffix(base, "/")
	count := 0
	for path := range r.previous {
		if trimmed == "" {
			if !strings.Contains(path, "/") {
				count++
			}
			continue
		}
		if !strings.HasPrefix(path, trimmed+"/") || strings.Contains(strings.TrimPrefix(path, trimmed+"/"), "/") {
			continue
		}
		count++
	}
	return count, true
}

// fullScanDue reports whether the committed view is old enough to force a
// complete comparison, the frozen fullScanDue.
func fullScanDue(snapshot Snapshot, days float64, now time.Time) bool {
	if days <= 0 {
		return false
	}
	if snapshot.FullScanTime == 0 {
		return true
	}
	return now.Unix()-snapshot.FullScanTime >= int64(days*86400)
}

func indexEntries(entries []Entry) map[string]Entry {
	out := make(map[string]Entry, len(entries))
	for _, entry := range entries {
		out[entry.Path] = entry
	}
	return out
}

// scanSourceTree lists the whole source without touching any target. It is the
// scan an incremental run needs before it can diff against the snapshot.
func (r *run) scanSourceTree(ctx context.Context, directory, root string) error {
	if r.stopped() {
		return nil
	}
	base := relativeBase(directory, root)
	entries, err := r.listDir(ctx, listOptions{Path: NormalizeRoot(directory), Root: root, Base: base,
		Source: true, FirstTarget: true, Strict: true, Fresh: true})
	if err != nil {
		return err
	}
	r.recordSourceEntries(entries)
	for _, entry := range entries {
		if !entry.IsDir {
			continue
		}
		if err := r.scanSourceTree(ctx, directory+entry.Name()+"/", root); err != nil {
			return err
		}
	}
	return nil
}

func relativeBase(directory, root string) string {
	root = NormalizeRoot(root)
	directory = NormalizeRoot(directory)
	if directory == root {
		return ""
	}
	return strings.TrimPrefix(directory, root)
}

// Name is the entry name without the directory marker.
func (e Entry) Name() string {
	trimmed := strings.TrimSuffix(e.Path, "/")
	if cut := strings.LastIndex(trimmed, "/"); cut >= 0 {
		return trimmed[cut+1:]
	}
	return trimmed
}

// localPath is the entry path relative to the listed directory.
func (e Entry) localPath(base string) string { return strings.TrimPrefix(e.Path, base) }

// recordSourceEntries keeps the scanned view the snapshot commit and the
// periodic comparison are built from.
func (r *run) recordSourceEntries(entries []Entry) {
	r.sourceAttempted = true
	for _, entry := range entries {
		r.sourceSnapshot[entry.Path] = entry
	}
}

// compare lists one source directory and its target peer, deletes what a full
// sync must remove and queues every file that has to be copied.
func (r *run) compare(ctx context.Context, srcDir, dstDir, dstRoot, base string, firstTarget bool) error {
	if r.stopped() {
		return nil
	}
	srcFiles, err := r.listDir(ctx, listOptions{Path: srcDir, Root: NormalizeRoot(r.runner.Job.SrcPath),
		Base: base, Source: true, FirstTarget: firstTarget, Strict: true})
	if err != nil {
		return err
	}
	if firstTarget {
		r.recordSourceEntries(srcFiles)
	}
	if r.incompleteSource(srcDir, base, len(srcFiles)) {
		return nil
	}
	isTargetRoot := NormalizeRoot(dstDir) == NormalizeRoot(dstRoot)
	dstFiles, err := r.listDir(ctx, listOptions{Path: dstDir, Root: dstRoot, Base: base, Strict: false})
	if err != nil {
		if !isTargetRoot || cancelled(err) {
			return nil
		}
		dstFiles, err = r.recoverTargetRoot(ctx, srcDir, dstDir, dstRoot, base, firstTarget)
		if err != nil {
			return nil
		}
	}
	if r.runner.Job.Method == MethodFullSync {
		if NormalizeRoot(srcDir) == NormalizeRoot(r.runner.Job.SrcPath) && len(srcFiles) == 0 && len(dstFiles) > 0 {
			// An unmounted drive leaves an empty mount point behind; deleting the
			// target for it would destroy the only remaining copy.
			r.protectEmptySource(srcDir, dstDir)
			return nil
		}
		if err := r.removeExtras(ctx, srcFiles, dstFiles, dstDir, dstRoot, base, firstTarget); err != nil {
			return err
		}
	}
	target := indexEntries(dstFiles)
	if r.runner.Job.Method == MethodFullSync && r.runner.Job.UseCacheT && r.internalClient() && hasExtra(srcFiles, dstFiles) {
		// A cached target may predate an external deletion: re-read it before
		// deleting anything the source still has.
		if fresh, err := r.listDir(ctx, listOptions{Path: dstDir, Root: dstRoot, Base: base, Fresh: true}); err == nil {
			target = indexEntries(fresh)
		}
	}
	for _, entry := range srcFiles {
		if r.stopped() {
			return nil
		}
		childSrc := srcDir + entry.Name() + "/"
		childDst := dstDir + entry.Name() + "/"
		if entry.IsDir {
			if _, ok := target[entry.Path]; !ok {
				if err := r.copyAll(ctx, childSrc, childDst, dstRoot, base+entry.Name()+"/", firstTarget); err != nil {
					return err
				}
				continue
			}
			if err := r.compare(ctx, childSrc, childDst, dstRoot, base+entry.Name()+"/", firstTarget); err != nil {
				return err
			}
			continue
		}
		if !r.runner.Job.FileSizeAllowed(entry.SizeOrZero()) {
			continue
		}
		movePending := r.runner.Job.Method == MethodMove && r.previous != nil &&
			!sourceEntryChanged(previousEntry(r.previous, entry.Path), entry)
		if movePending {
			if r.verifyTargetCopies(ctx, []string{dstDir}, entry.Name(), entry) == nil {
				r.record(r.item(srcDir, dstDir, entry.Name(), entry, TypeMove))
				continue
			}
		}
		targetEntry, exists := target[entry.Path]
		if r.runner.Job.Method == MethodMove && exists {
			// A move never overwrites: the frozen path refuses an existing target
			// name even when the content matches, so the source stays put.
			typed := &Error{Code: CodeMoveTargetExists, Params: []string{dstDir + entry.Name()}}
			r.record(Item{SrcPath: text(NormalizeRoot(srcDir)), DstPath: text(NormalizeRoot(dstDir)),
				FileName: text(entry.Name()), FileSize: number(entry.SizeOrZero()), Type: TypeMove,
				Status: StatusFailed, Reason: typed, ErrMsg: text(message(typed))})
			continue
		}
		if !r.needCopy(entry, targetEntry, exists, movePending) {
			if r.runner.Job.Method == MethodMove {
				r.record(r.item(srcDir, dstDir, entry.Name(), entry, TypeMove))
			}
			continue
		}
		r.queue(entry, srcDir, dstDir, entry.Name())
	}
	return nil
}

func previousEntry(previous map[string]Entry, relative string) *Entry {
	entry, ok := previous[relative]
	if !ok {
		return nil
	}
	return &entry
}

func hasExtra(source, target []Entry) bool {
	known := make(map[string]struct{}, len(source))
	for _, entry := range source {
		known[entry.Path] = struct{}{}
	}
	for _, entry := range target {
		if _, ok := known[entry.Path]; !ok {
			return true
		}
	}
	return false
}

// needCopy is the frozen copy decision, in the frozen order.
func (r *run) needCopy(entry Entry, target Entry, exists, movePending bool) bool {
	if r.runner.Job.Method == MethodMove && !movePending {
		return true
	}
	if r.sourceChanged(entry) {
		return true
	}
	if !exists {
		return true
	}
	if target.SizeOrZero() != entry.SizeOrZero() {
		return true
	}
	return compareHashesDiffer(entry.ContentHashes, target.ContentHashes, r.internalClient())
}

// sourceChanged reports a source file that differs from the committed view.
// Without a committed view there is nothing to compare against, so the size rule
// decides alone (the frozen sourceFileChangedSinceSnapshot).
func (r *run) sourceChanged(entry Entry) bool {
	if r.previous == nil {
		return false
	}
	return sourceEntryChanged(previousEntry(r.previous, entry.Path), entry)
}

// removeExtras deletes target entries a full sync must remove. Files go first:
// on a case-insensitive target a rename would otherwise delete the copy that was
// just written.
func (r *run) removeExtras(ctx context.Context, source, target []Entry, dstDir, dstRoot, base string, firstTarget bool) error {
	known := indexEntries(source)
	for _, entry := range target {
		if r.stopped() {
			return nil
		}
		if _, ok := known[entry.Path]; ok {
			continue
		}
		if entry.IsDir {
			if !r.runner.Job.Exclude.Empty() || r.runner.Job.HasSizeFilter() {
				if err := r.removeTargetOnly(ctx, dstDir+entry.Name()+"/", dstRoot, firstTarget); err != nil {
					return err
				}
				continue
			}
			if err := r.deleteEntry(ctx, dstDir, entry.Name()+"/", nil); err != nil {
				return err
			}
			continue
		}
		if !r.runner.Job.FileSizeAllowed(entry.SizeOrZero()) {
			continue
		}
		if err := r.deleteEntry(ctx, dstDir, entry.Name(), entry.Size); err != nil {
			return err
		}
	}
	return nil
}

// removeTargetOnly deletes the eligible files below a target-only directory. A
// filtered listing cannot prove the directory is empty, so the directory itself
// is removed only when nothing is left and no filter is configured.
func (r *run) removeTargetOnly(ctx context.Context, directory, dstRoot string, firstTarget bool) error {
	entries, err := r.listDir(ctx, listOptions{Path: directory, Root: dstRoot, Fresh: true})
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if r.stopped() {
			return nil
		}
		if entry.IsDir {
			if err := r.removeTargetOnly(ctx, directory+entry.Name()+"/", dstRoot, firstTarget); err != nil {
				return err
			}
			continue
		}
		if r.runner.Job.FileSizeAllowed(entry.SizeOrZero()) {
			if err := r.deleteEntry(ctx, directory, entry.Name(), entry.Size); err != nil {
				return err
			}
		}
	}
	if r.runner.Job.Exclude.Empty() && !r.runner.Job.HasSizeFilter() && !r.stopped() {
		remaining, err := r.listDir(ctx, listOptions{Path: directory, Root: dstRoot, Fresh: true})
		if err != nil || len(remaining) > 0 {
			return nil
		}
		parent, name := path.Split(strings.TrimSuffix(directory, "/"))
		return r.deleteEntry(ctx, NormalizeRoot(parent), name+"/", nil)
	}
	return nil
}

// copyAll recreates a directory and everything below it on a target that does
// not have it yet, so no target listing is needed.
func (r *run) copyAll(ctx context.Context, srcDir, dstDir, dstRoot, base string, firstTarget bool) error {
	if r.stopped() {
		return nil
	}
	if err := r.runner.Client.Mkdir(ctx, dstDir); err != nil {
		if cancelled(err) {
			return nil
		}
		r.recordRootFailure(errorFor(CodeScanError, "dst", err.Error()), false)
		r.record(Item{TaskID: r.taskID, SrcPath: text(NormalizeRoot(srcDir)), DstPath: text(NormalizeRoot(dstDir)),
			IsPath: true, Type: TypeCopy, Status: StatusFailed, CreateTime: r.now().Unix(),
			Reason: errorFor(CodeScanError, "dst", err.Error())})
		return nil
	}
	r.invalidate(ctx, dstDir, "directory", nil)
	r.record(Item{TaskID: r.taskID, SrcPath: text(NormalizeRoot(srcDir)), DstPath: text(NormalizeRoot(dstDir)),
		IsPath: true, Type: TypeCopy, Status: StatusSuccess, CreateTime: r.now().Unix()})
	entries, err := r.listDir(ctx, listOptions{Path: srcDir, Root: NormalizeRoot(r.runner.Job.SrcPath),
		Base: base, Source: true, FirstTarget: firstTarget, Strict: true})
	if err != nil {
		return nil
	}
	if firstTarget {
		r.recordSourceEntries(entries)
	}
	for _, entry := range entries {
		if r.stopped() {
			return nil
		}
		if entry.IsDir {
			if err := r.copyAll(ctx, srcDir+entry.Name()+"/", dstDir+entry.Name()+"/", dstRoot, base+entry.Name()+"/", firstTarget); err != nil {
				return err
			}
			continue
		}
		if r.runner.Job.FileSizeAllowed(entry.SizeOrZero()) {
			r.queue(entry, srcDir, dstDir, entry.Name())
		}
	}
	return nil
}

// recoverTargetRoot creates a missing target root and re-reads it; a root that
// still cannot be listed counts as a failed target root.
func (r *run) recoverTargetRoot(ctx context.Context, srcDir, dstDir, dstRoot, base string, firstTarget bool) ([]Entry, error) {
	if !r.stopped() {
		if err := r.runner.Client.Mkdir(ctx, dstDir); err == nil {
			entries, err := r.listDir(ctx, listOptions{Path: dstDir, Root: dstRoot, Base: base, Fresh: true})
			if err == nil {
				if len(entries) == 0 {
					r.record(Item{TaskID: r.taskID, SrcPath: text(NormalizeRoot(srcDir)), DstPath: text(NormalizeRoot(dstDir)),
						IsPath: true, Type: TypeCopy, Status: StatusSuccess, CreateTime: r.now().Unix()})
				}
				r.invalidate(ctx, dstDir, "directory", nil)
				return entries, nil
			}
		}
	}
	typed := &Error{Code: CodeScanError, Params: []string{"dst", "target root unavailable"}}
	r.recordRootFailure(typed, false)
	r.record(Item{TaskID: r.taskID, DstPath: text(NormalizeRoot(dstDir)), IsPath: true, Type: TypeCopy,
		Status: StatusFailed, CreateTime: r.now().Unix(), Reason: typed, ErrMsg: text(typed.Error())})
	return nil, typed
}

// protectEmptySource is the frozen empty-source guard: a full sync that sees no
// source entry must fail and leave the target alone.
func (r *run) protectEmptySource(srcDir, dstDir string) {
	typed := &Error{Code: CodeSourceEmptyProtect, Params: []string{NormalizeRoot(srcDir), NormalizeRoot(dstDir)}}
	r.sourceFailed = true
	r.recordRootFailure(typed, true)
	r.record(Item{TaskID: r.taskID, SrcPath: text(NormalizeRoot(srcDir)), DstPath: text(NormalizeRoot(dstDir)),
		IsPath: true, Type: TypeCopy, Status: StatusFailed, CreateTime: r.now().Unix(), Reason: typed,
		ErrMsg: text(typed.Error())})
}

func errorFor(code string, params ...string) *Error { return &Error{Code: code, Params: params} }

// planFromSnapshot turns the difference between the committed view and the
// fresh source scan into work, without listing any target directory.
func (r *run) planFromSnapshot(ctx context.Context, stored []Entry, dstRoots []string) error {
	job := r.runner.Job
	current := r.sourceSnapshot
	changed := make([]Entry, 0, len(current))
	newDirectories := make([]Entry, 0, len(current))
	for relative, entry := range current {
		if entry.IsDir {
			if previous, ok := r.previous[relative]; !ok || !previous.IsDir {
				newDirectories = append(newDirectories, entry)
			}
			continue
		}
		if job.FileSizeAllowed(entry.SizeOrZero()) && sourceEntryChanged(previousEntry(r.previous, relative), entry) {
			changed = append(changed, entry)
		}
	}
	removed := make([]Entry, 0, len(r.previous))
	for relative, entry := range r.previous {
		now, ok := current[relative]
		if !ok || now.IsDir != entry.IsDir {
			removed = append(removed, entry)
		}
	}
	if job.Method == MethodFullSync && len(r.previous) > 0 && len(current) == 0 {
		r.protectEmptySource(job.SrcPath, strings.Join(dstRoots, ":"))
		return nil
	}
	if job.Method == MethodFullSync && shortListing(len(current), len(r.previous)) {
		// The scan saw far fewer entries than the committed view: an incomplete
		// listing must not be read as mass deletion at the source.
		typed := &Error{Code: CodeSourceListingIncomplete,
			Params: []string{NormalizeRoot(job.SrcPath), itoa(int64(len(current))), itoa(int64(len(r.previous)))}}
		r.sourceFailed = true
		r.recordRootFailure(typed, true)
		r.record(Item{SrcPath: text(NormalizeRoot(job.SrcPath)), IsPath: true, Type: TypeCopy,
			Status: StatusFailed, Reason: typed, ErrMsg: text(message(typed))})
		return nil
	}
	sort.Slice(changed, func(i, j int) bool { return changed[i].Path < changed[j].Path })
	sort.Slice(newDirectories, func(i, j int) bool {
		if strings.Count(newDirectories[i].Path, "/") != strings.Count(newDirectories[j].Path, "/") {
			return strings.Count(newDirectories[i].Path, "/") < strings.Count(newDirectories[j].Path, "/")
		}
		return newDirectories[i].Path < newDirectories[j].Path
	})
	srcRoot := NormalizeRoot(job.SrcPath)
	for _, dstRoot := range dstRoots {
		failedPrefixes := make([]string, 0, 2)
		if job.Method == MethodMove {
			for _, entry := range current {
				if r.stopped() {
					return nil
				}
				if entry.IsDir || !job.FileSizeAllowed(entry.SizeOrZero()) || sourceEntryChanged(previousEntry(r.previous, entry.Path), entry) {
					continue
				}
				src, name := EntryLocation(srcRoot, entry.Path)
				dst, _ := EntryLocation(dstRoot, entry.Path)
				if err := r.verifyTargetCopies(ctx, []string{dst}, name, entry); err == nil {
					r.record(r.item(src, dst, name, entry, TypeMove))
				} else {
					r.queue(entry, src, dst, name)
				}
			}
		}
		if job.Method == MethodFullSync {
			if err := r.deleteRemoved(ctx, dstRoot, removed); err != nil {
				return nil
			}
		}
		for _, entry := range newDirectories {
			if blockedBy(failedPrefixes, entry.Path) {
				continue
			}
			dst := dstRoot + entry.Path + "/"
			src := srcRoot + entry.Path + "/"
			item := Item{TaskID: r.taskID, SrcPath: text(src), DstPath: text(dst), IsPath: true, Type: TypeCopy,
				Status: StatusSuccess, CreateTime: r.now().Unix()}
			if err := r.runner.Client.Mkdir(ctx, dst); err != nil {
				item.Status = StatusFailed
				item.Reason = &Error{Code: CodeScanError, Params: []string{"dst", err.Error()}}
				item.ErrMsg = text(message(item.Reason))
				failedPrefixes = append(failedPrefixes, entry.Path)
			}
			r.invalidate(ctx, dst, "directory", nil)
			r.record(item)
		}
		for _, entry := range changed {
			if blockedBy(failedPrefixes, entry.Path) {
				continue
			}
			src, name := EntryLocation(srcRoot, entry.Path)
			dst, _ := EntryLocation(dstRoot, entry.Path)
			r.queue(entry, src, dst, name)
		}
	}
	return nil
}

func blockedBy(prefixes []string, relative string) bool {
	for _, prefix := range prefixes {
		if pathWithin(relative, prefix) {
			return true
		}
	}
	return false
}

// deleteRemoved applies source removals known from the snapshot. It deletes the
// tracked files first and removes a tracked directory only when it is empty.
func (r *run) deleteRemoved(ctx context.Context, dstRoot string, removed []Entry) error {
	for _, entry := range removed {
		if entry.IsDir || !r.runner.Job.FileSizeAllowed(entry.SizeOrZero()) {
			continue
		}
		directory, name := EntryLocation(dstRoot, entry.Path)
		if err := r.deleteEntry(ctx, directory, name, entry.Size); err != nil {
			return err
		}
	}
	directories := make([]Entry, 0, len(removed))
	for _, entry := range removed {
		if entry.IsDir {
			directories = append(directories, entry)
		}
	}
	sort.Slice(directories, func(i, j int) bool {
		if strings.Count(directories[i].Path, "/") != strings.Count(directories[j].Path, "/") {
			return strings.Count(directories[i].Path, "/") > strings.Count(directories[j].Path, "/")
		}
		return directories[i].Path > directories[j].Path
	})
	for _, entry := range directories {
		if r.stopped() {
			return nil
		}
		directory, name := EntryLocation(dstRoot, entry.Path)
		children, err := r.listDir(ctx, listOptions{Path: directory + name + "/", Root: dstRoot, Fresh: true})
		if err != nil {
			continue
		}
		if len(children) == 0 {
			if err := r.deleteEntry(ctx, directory, name+"/", nil); err != nil {
				return err
			}
		}
	}
	return nil
}
