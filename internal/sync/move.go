package sync

import (
	"context"
	"sort"
	"strings"
)

// finalizeMove deletes each source file once every target holds a verified copy.
//
// Files are decided one by one: a file that failed for any target keeps its
// source but no longer blocks the other files that were fully delivered. Before
// the delete, every target copy is re-read and the source metadata is read again,
// so a file that changed between the copy and the delete stays at the source.
func (r *run) finalizeMove(ctx context.Context) {
	if r.runner.Job.Method != MethodMove {
		return
	}
	r.mutex.Lock()
	breakNow := r.breakNow || r.reportErr != nil
	r.mutex.Unlock()
	if breakNow {
		return
	}
	root := NormalizeRoot(r.runner.Job.SrcPath)
	destinationRoots := make([]string, 0, len(r.runner.Job.DstPaths))
	for _, destination := range r.runner.Job.DstPaths {
		destinationRoots = append(destinationRoots, NormalizeRoot(destination))
	}
	entries := make([]Entry, 0, len(r.sourceSnapshot))
	for _, entry := range r.sourceSnapshot {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	moved := make([]string, 0, len(entries))
	for _, entry := range entries {
		if r.stopped() {
			break
		}
		if entry.IsDir || !r.runner.Job.FileSizeAllowed(entry.SizeOrZero()) {
			continue
		}
		srcDir, name := EntryLocation(root, entry.Path)
		matching := r.moveItems(srcDir, name)
		if anyFailed(matching) {
			continue
		}
		expected := make(map[string]struct{}, len(destinationRoots))
		for _, destinationRoot := range destinationRoots {
			directory, _ := EntryLocation(destinationRoot, entry.Path)
			expected[directory] = struct{}{}
		}
		delivered := make(map[string]struct{}, len(matching))
		for _, item := range matching {
			delivered[NormalizeRoot(item.TargetDir())] = struct{}{}
		}
		if len(matching) != len(delivered) || !sameSet(delivered, expected) {
			r.markMoveFailure(matching, srcDir, name, entry, errorFor(CodeMoveDeliveryIncomplete))
			continue
		}
		destinations := make([]string, 0, len(expected))
		for directory := range expected {
			destinations = append(destinations, directory)
		}
		sort.Strings(destinations)
		if err := r.verifyTargetCopies(ctx, destinations, name, entry); err != nil {
			r.markMoveFailure(matching, srcDir, name, entry, err)
			continue
		}
		fresh, err := r.freshFileDetail(ctx, srcDir, name)
		if err != nil {
			r.markMoveFailure(matching, srcDir, name, entry, errorFor(CodeMoveTargetVerifyFailed, srcDir+name, err.Error()))
			continue
		}
		if fresh != nil && (fresh.IsDir || fresh.SizeOrZero() != entry.SizeOrZero()) {
			r.markMoveFailure(matching, srcDir, name, entry, errorFor(CodeSourceChangedDuringMove))
			continue
		}
		if fresh == nil {
			// Already gone: the previous run delivered it and was interrupted
			// before the record was written.
			moved = append(moved, entry.Path)
			continue
		}
		if entry.Fingerprint == "" {
			r.markMoveFailure(matching, srcDir, name, entry, errorFor(CodeSourceVersionUnavailable))
			continue
		}
		if fresh.Fingerprint != entry.Fingerprint {
			r.markMoveFailure(matching, srcDir, name, entry, errorFor(CodeSourceChangedDuringMove))
			continue
		}
		if err := r.runner.Client.DeleteFile(ctx, srcDir, []string{name}); err != nil {
			if cancelled(err) {
				break
			}
			r.markMoveFailure(matching, srcDir, name, entry, errorFor(CodeCopySuccessButDeleteFail, err.Error()))
			continue
		}
		r.invalidate(ctx, srcDir+name, "delete", nil)
		moved = append(moved, entry.Path)
	}
	r.removeMovedDirectories(ctx, moved)
}

// moveItems returns the queued or finished move records of one source file.
func (r *run) moveItems(srcDir, name string) []*Item {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	out := make([]*Item, 0, 2)
	for _, item := range r.items {
		if item.Type != TypeMove || item.IsPath || item.Name() != name || item.SourceDir() != NormalizeRoot(srcDir) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func anyFailed(items []*Item) bool {
	for _, item := range items {
		if item.Status != StatusSuccess {
			return true
		}
	}
	return false
}

func sameSet(first, second map[string]struct{}) bool {
	if len(first) != len(second) {
		return false
	}
	for key := range first {
		if _, ok := second[key]; !ok {
			return false
		}
	}
	return true
}

// markMoveFailure keeps the source and explains which check refused the delete.
func (r *run) markMoveFailure(matching []*Item, srcDir, name string, entry Entry, err error) {
	msg, typed := reason(err)
	if typed == nil {
		typed = &Error{Code: CodeMoveTargetVerifyFailed, Params: []string{msg}}
	}
	if len(matching) > 0 {
		for _, item := range matching {
			item.Status = StatusFailed
			item.RapidUpload = false
			item.Reason = typed
			item.ErrMsg = text(msg)
		}
		return
	}
	r.record(Item{SrcPath: text(NormalizeRoot(srcDir)), FileName: text(name), FileSize: number(entry.SizeOrZero()),
		Type: TypeMove, Status: StatusFailed, Reason: typed, ErrMsg: text(msg)})
}

// removeMovedDirectories removes source subdirectories emptied by this run. A
// directory goes only when at least one file below it moved, nothing below it
// failed, and a fresh listing shows no files left.
func (r *run) removeMovedDirectories(ctx context.Context, movedPaths []string) {
	if len(movedPaths) == 0 || r.retrying {
		// A retry is authorized for one file, not for its parent directories.
		return
	}
	root := NormalizeRoot(r.runner.Job.SrcPath)
	blocked := map[string]struct{}{}
	r.mutex.Lock()
	for _, item := range r.items {
		if item.Status == StatusSuccess || item.IsPath || item.SourceDir() == "" ||
			!strings.HasPrefix(item.SourceDir(), root) {
			continue
		}
		location := strings.Trim(item.SourceDir()[len(root):], "/")
		if name := item.Name(); name != "" {
			location = strings.TrimPrefix(location+"/"+name, "/")
		}
		blocked[location] = struct{}{}
	}
	r.mutex.Unlock()
	candidates := map[string]struct{}{}
	for _, moved := range movedPaths {
		parts := strings.Split(strings.TrimSuffix(moved, "/"), "/")
		for depth := 1; depth < len(parts); depth++ {
			candidates[strings.Join(parts[:depth], "/")] = struct{}{}
		}
	}
	ordered := make([]string, 0, len(candidates))
	for candidate := range candidates {
		ordered = append(ordered, candidate)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if strings.Count(ordered[i], "/") != strings.Count(ordered[j], "/") {
			return strings.Count(ordered[i], "/") > strings.Count(ordered[j], "/")
		}
		return ordered[i] < ordered[j]
	})
	removed := map[string]struct{}{}
	for _, candidate := range ordered {
		if r.stopped() {
			return
		}
		if isBlocked(blocked, candidate) {
			continue
		}
		if alreadyRemoved(removed, candidate) {
			continue
		}
		directory, name := EntryLocation(root, candidate)
		if !r.holdsOnlyEmptyDirectories(ctx, NormalizeRoot(directory)+name+"/", 0) {
			continue
		}
		if err := r.runner.Client.DeleteFile(ctx, directory, []string{name}); err != nil {
			if cancelled(err) {
				continue
			}
			item := Item{SrcPath: text(NormalizeRoot(directory) + name + "/"), IsPath: true, Type: TypeMove,
				Status: StatusFailed, Reason: errorFor(CodeMoveRemoveDirFail, err.Error()), ErrMsg: text(err.Error())}
			r.record(item)
			continue
		}
		r.invalidate(ctx, directory+name, "delete", nil)
		removed[candidate] = struct{}{}
		for key := range r.sourceSnapshot {
			if key == candidate || strings.HasPrefix(key, candidate+"/") {
				delete(r.sourceSnapshot, key)
			}
		}
		r.record(Item{SrcPath: text(NormalizeRoot(directory) + name + "/"), IsPath: true, Type: TypeMove,
			Status: StatusSuccess})
	}
}

func isBlocked(blocked map[string]struct{}, candidate string) bool {
	for other := range blocked {
		if pathWithin(other, candidate) {
			return true
		}
	}
	return false
}

func alreadyRemoved(removed map[string]struct{}, candidate string) bool {
	for done := range removed {
		if pathWithin(candidate, done) {
			return true
		}
	}
	return false
}

// holdsOnlyEmptyDirectories checks a fresh listing; a depth guard stops a
// misbehaving backend from recursing forever.
func (r *run) holdsOnlyEmptyDirectories(ctx context.Context, directory string, depth int) bool {
	if depth > 64 {
		return false
	}
	entries, err := r.listDir(ctx, listOptions{Path: directory, Root: directory, Fresh: true})
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir {
			return false
		}
		if !r.holdsOnlyEmptyDirectories(ctx, directory+entry.Name()+"/", depth+1) {
			return false
		}
	}
	return true
}
