package sync

import (
	"context"
	"path"
	"path/filepath"
	"testing"
	"time"
)

// TestExcludedSourceEntriesAreSkipped keeps the frozen filter carrier: a pattern
// removes the entry from the plan and from the committed view.
func TestExcludedSourceEntriesAreSkipped(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "keep.txt"), "keep")
	writeFile(t, filepath.Join(source, "debug.log"), "log")
	writeFile(t, filepath.Join(source, "skip", "deep.txt"), "deep")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	runner, _ := testRunner(t, client, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodFullSync, Exclude: ParseExclude("*.log:skip")})
	if _, err := runner.Run(context.Background(), 70); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !exists(filepath.Join(target, "keep.txt")) {
		t.Fatal("an included file must be copied")
	}
	if exists(filepath.Join(target, "debug.log")) {
		t.Fatal("an excluded file must not be copied")
	}
	if exists(filepath.Join(target, "skip")) {
		t.Fatal("an excluded directory must not be created")
	}
}

// TestExcludedTargetEntriesSurviveFullSync is the frozen rule that target
// exclusions still protect target-only entries from a deletion.
func TestExcludedTargetEntriesSurviveFullSync(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "keep.txt"), "keep")
	writeFile(t, filepath.Join(target, "notes.md"), "mine")
	writeFile(t, filepath.Join(target, "archive", "old.md"), "old")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	runner, _ := testRunner(t, client, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodFullSync, Exclude: ParseExclude("*.md")})
	result, err := runner.Run(context.Background(), 71)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskSuccess {
		t.Fatalf("status = %d: %v", result.Status, describe(result.Items))
	}
	if got := readFile(t, filepath.Join(target, "notes.md")); got != "mine" {
		t.Fatalf("notes.md = %q", got)
	}
	if got := readFile(t, filepath.Join(target, "archive", "old.md")); got != "old" {
		t.Fatalf("archive/old.md = %q", got)
	}
	if !exists(filepath.Join(target, "keep.txt")) {
		t.Fatal("the included file must still be copied")
	}
}

// TestSizeFilterSkipsFiles keeps the persisted min/max filter order.
func TestSizeFilterSkipsFiles(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "tiny.txt"), "x")
	writeFile(t, filepath.Join(source, "medium.txt"), "abcdefgh")
	writeFile(t, filepath.Join(source, "huge.txt"), "0123456789012345678901234567890123456789")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	minimum, maximum := int64(4), int64(20)
	runner, _ := testRunner(t, client, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodFullSync, MinFileSize: &minimum, MaxFileSize: &maximum})
	if _, err := runner.Run(context.Background(), 72); err != nil {
		t.Fatalf("run: %v", err)
	}
	if exists(filepath.Join(target, "tiny.txt")) || exists(filepath.Join(target, "huge.txt")) {
		t.Fatal("files outside the size filter must not be copied")
	}
	if got := readFile(t, filepath.Join(target, "medium.txt")); got != "abcdefgh" {
		t.Fatalf("medium.txt = %q", got)
	}
}

// TestValidatePathsRejectsOverlap covers the overlap guard, including the
// case-insensitive comparison an SMB or Windows target needs.
func TestValidatePathsRejectsOverlap(t *testing.T) {
	if err := ValidatePaths("/disk/data", []string{"/disk/data"}); CodeOf(err) != CodeSourceTargetOverlap {
		t.Fatalf("self copy = %v", err)
	}
	if err := ValidatePaths("/disk/data", []string{"/DISK/Data/backup"}); CodeOf(err) != CodeSourceTargetOverlap {
		t.Fatalf("case folded nested target = %v", err)
	}
	if err := ValidatePaths("/disk/a", []string{"/disk/b", "/disk/b/sub"}); CodeOf(err) != CodeDestinationPathsOverlap {
		t.Fatalf("nested targets = %v", err)
	}
	if err := ValidatePaths("/disk/a", []string{"/disk/b", "/disk/c"}); err != nil {
		t.Fatalf("independent targets = %v", err)
	}
}

// watchStore fails the run when the sync layer writes while a transfer is still
// unfinished: the architecture requires the network wait to stay outside any
// database write.
type watchStore struct {
	*MemoryStore
	client *spy
	peek   *int32
}

func (w *watchStore) check() {
	if w.client.liveCopies() > 0 {
		*w.peek = *w.peek + 1
	}
}

func (w *watchStore) AddTaskItems(ctx context.Context, items []Item) error {
	w.check()
	return w.MemoryStore.AddTaskItems(ctx, items)
}

func (w *watchStore) UpdateTaskStatus(ctx context.Context, taskID int64, status int, errMsg *string, counts Counts) error {
	w.check()
	return w.MemoryStore.UpdateTaskStatus(ctx, taskID, status, errMsg, counts)
}

// A checkpoint may run while other files still transfer; what the rule forbids is
// writing one file progress before that file transfer finished.
func (w *watchStore) CheckpointSourceFile(ctx context.Context, jobID int64, entry Entry, identity string, dirs []Entry) error {
	if !w.client.transferFinished(path.Base(entry.Path)) {
		*w.peek = *w.peek + 1
	}
	return w.MemoryStore.CheckpointSourceFile(ctx, jobID, entry, identity, dirs)
}

func (w *watchStore) ReplaceSourceSnapshot(ctx context.Context, jobID int64, entries []Entry, identity string, fullScan bool) error {
	w.check()
	return w.MemoryStore.ReplaceSourceSnapshot(ctx, jobID, entries, identity, fullScan)
}

func (w *watchStore) SaveRetryResult(ctx context.Context, taskID, itemID int64, status int, reason *Error) error {
	w.check()
	return w.MemoryStore.SaveRetryResult(ctx, taskID, itemID, status, reason)
}

// TestNoStoreWriteWhileTransferInFlight is the executable form of "a file transfer
// never holds a database write". Every persistence call of a full run is observed;
// none of them may happen while a copy is unfinished.
func TestNoStoreWriteWhileTransferInFlight(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	for index := 0; index < 5; index++ {
		writeFile(t, filepath.Join(source, "f"+itoa(int64(index))+".txt"), "payload")
	}
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	watcher := &spy{Client: built}
	violations := int32(0)
	store := &watchStore{MemoryStore: NewMemoryStore(), client: watcher, peek: &violations}
	runner := &Runner{Job: Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync,
		SourceMode: 1, Exclude: &Exclude{}}, Client: watcher, Store: store, Cache: NewDirectoryCache(nil),
		Concurrency: 3, PollInterval: 2 * time.Millisecond, Timeout: 10 * time.Second}
	result, err := runner.Run(context.Background(), 74)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskSuccess {
		t.Fatalf("status = %d: %v", result.Status, describe(result.Items))
	}
	if violations != 0 {
		t.Fatalf("%d database writes happened while a transfer was in flight", violations)
	}
	if len(store.Items()) == 0 {
		t.Fatal("the run must persist its records")
	}
}
