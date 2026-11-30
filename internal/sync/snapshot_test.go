package sync

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func timeAt(seconds int64) time.Time { return time.Unix(seconds, 0) }

// TestIncrementalRunDiffersAgainstSnapshot is the second-run path: the committed
// source view drives the plan, so an unchanged file is not copied again, a new
// file is, and a removed file is deleted from the target.
func TestIncrementalRunDiffersAgainstSnapshot(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "stable.txt"), "stable")
	writeFile(t, filepath.Join(source, "changed.txt"), "v1")
	writeFile(t, filepath.Join(source, "gone.txt"), "gone")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	watcher := &spy{Client: client}
	runner, store := testRunner(t, watcher, Job{ID: 5, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodFullSync, SourceMode: 1})
	first, err := runner.Run(context.Background(), 40)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if first.Status != TaskSuccess {
		t.Fatalf("first status = %d: %v", first.Status, describe(first.Items))
	}
	if copies := copiesOf(first.Items); copies != 3 {
		t.Fatalf("first run copied %d files, want 3: %v", copies, describe(first.Items))
	}
	snapshot, err := store.SourceSnapshot(context.Background(), 5)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if !snapshot.Initialized || len(snapshot.Entries) != 3 {
		t.Fatalf("committed view = %d entries (initialized %v)", len(snapshot.Entries), snapshot.Initialized)
	}
	writeFile(t, filepath.Join(source, "changed.txt"), "version two")
	writeFile(t, filepath.Join(source, "added.txt"), "added")
	if err := removeFile(filepath.Join(source, "gone.txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	second, err := runner.Run(context.Background(), 41)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if second.Status != TaskSuccess {
		t.Fatalf("second status = %d: %v", second.Status, describe(second.Items))
	}
	if got := readFile(t, filepath.Join(target, "changed.txt")); got != "version two" {
		t.Fatalf("changed.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(target, "added.txt")); got != "added" {
		t.Fatalf("added.txt = %q", got)
	}
	if exists(filepath.Join(target, "gone.txt")) {
		t.Fatal("a removed source file must be deleted from the target")
	}
	for _, item := range second.Items {
		if item.Name() == "stable.txt" && item.Status == StatusSuccess && !item.IsPath {
			t.Fatalf("an unchanged file must not be copied again: %v", describe(second.Items))
		}
	}
	if copies := copiesOf(second.Items); copies != 2 {
		t.Fatalf("second run copied %d files, want 2: %v", copies, describe(second.Items))
	}
	snapshot, _ = store.SourceSnapshot(context.Background(), 5)
	if len(snapshot.Entries) != 3 {
		t.Fatalf("snapshot after the second run has %d entries", len(snapshot.Entries))
	}
}

// TestPeriodicFullCompareRepairsTarget shows why the periodic full pass exists:
// an incremental run leaves a hand-deleted target file alone, the full comparison
// puts it back.
func TestPeriodicFullCompareRepairsTarget(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "keep.txt"), "keep")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	runner, _ := testRunner(t, client, Job{ID: 6, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodFullSync, SourceMode: 1})
	if _, err := runner.Run(context.Background(), 42); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if err := removeFile(filepath.Join(target, "keep.txt")); err != nil {
		t.Fatalf("remove target: %v", err)
	}
	// An incremental run trusts the target: the file stays deleted, which is the
	// documented consequence of a user-visible cache choice.
	if _, err := runner.Run(context.Background(), 43); err != nil {
		t.Fatalf("incremental run: %v", err)
	}
	if exists(filepath.Join(target, "keep.txt")) {
		t.Fatal("an incremental run must not scan the target")
	}
	// The configured period has expired, so the next run compares everything.
	runner.Job.FullScanDays = 1
	runner.Now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	if _, err := runner.Run(context.Background(), 44); err != nil {
		t.Fatalf("periodic run: %v", err)
	}
	if got := readFile(t, filepath.Join(target, "keep.txt")); got != "keep" {
		t.Fatalf("the periodic full comparison must restore the file, got %q", got)
	}
}

// TestFullCompareDueWhenNeverCompared treats a missing full-scan marker as due.
func TestFullCompareDueWhenNeverCompared(t *testing.T) {
	now := timeAt(1_700_000_000)
	if !fullScanDue(Snapshot{Initialized: true}, 15, now) {
		t.Fatal("a view that was never fully compared must be due")
	}
	if fullScanDue(Snapshot{FullScanTime: now.Unix()}, 15, now) {
		t.Fatal("a fresh view must not be due")
	}
	if fullScanDue(Snapshot{FullScanTime: 1}, 0, now) {
		t.Fatal("a disabled period must never be due")
	}
}
