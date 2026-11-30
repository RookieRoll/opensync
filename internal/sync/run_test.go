package sync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestFullSyncCopiesNewAndChanged is a real sync over two temporary directories:
// the built-in engine, the local driver and the stream transfer all run for real.
func TestFullSyncCopiesNewAndChanged(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "a.txt"), "A")
	writeFile(t, filepath.Join(source, "b.txt"), "BB")
	writeFile(t, filepath.Join(source, "sub", "c.txt"), "CCC")
	writeFile(t, filepath.Join(target, "a.txt"), "A")
	writeFile(t, filepath.Join(target, "b.txt"), "B")
	writeFile(t, filepath.Join(target, "old.txt"), "old")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	runner, rec := testRunner(t, client, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	result, err := rec.run(context.Background(), runner, 7)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskSuccess {
		t.Fatalf("status = %d, items = %v", result.Status, describe(result.Items))
	}
	if got := readFile(t, filepath.Join(target, "b.txt")); got != "BB" {
		t.Fatalf("b.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(target, "sub", "c.txt")); got != "CCC" {
		t.Fatalf("sub/c.txt = %q", got)
	}
	if exists(filepath.Join(target, "old.txt")) {
		t.Fatal("a full sync must delete a target-only file")
	}
	if got := readFile(t, filepath.Join(target, "a.txt")); got != "A" {
		t.Fatalf("a.txt = %q", got)
	}
	if copies := copiesOf(result.Items); copies != 2 {
		t.Fatalf("copied %d files, want 2: %v", copies, describe(result.Items))
	}
}

// TestEmptySourceKeepsTarget is the empty-source guard: a full sync that finds no
// source entry must fail and leave every target byte in place.
func TestEmptySourceKeepsTarget(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(target, "keep.txt"), "keep me")
	writeFile(t, filepath.Join(target, "sub", "deep.txt"), "deep")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	runner, rec := testRunner(t, client, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	result, err := rec.run(context.Background(), runner, 8)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskFailed {
		t.Fatalf("status = %d, want failed", result.Status)
	}
	if got := readFile(t, filepath.Join(target, "keep.txt")); got != "keep me" {
		t.Fatalf("keep.txt = %q", got)
	}
	if !exists(filepath.Join(target, "sub", "deep.txt")) {
		t.Fatal("an empty source must not clear the target")
	}
	if found := codes(result.Items); !contains(found, CodeSourceEmptyProtect) {
		t.Fatalf("expected %s, records = %v", CodeSourceEmptyProtect, describe(result.Items))
	}
}

// TestCancelStopsTransfers aborts the run and leaves no partial destination file.
func TestCancelStopsTransfers(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	payload := make([]byte, 4096)
	for index := 0; index < 4; index++ {
		writeFile(t, filepath.Join(source, string(rune('a'+index))+".bin"), string(payload))
	}
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	flaky := &spy{Client: built, onCopy: func(name string) { cancel() }}
	runner, rec := testRunner(t, flaky, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	rec.concurrency = 1
	result, err := rec.run(ctx, runner, 10)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskAborted && result.Status != TaskPartial {
		t.Fatalf("status = %d: %v", result.Status, describe(result.Items))
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Size() != int64(len(payload)) && !entry.IsDir() {
			t.Fatalf("partial destination %q has %d bytes", entry.Name(), info.Size())
		}
	}
	if result.Counts.Other == 0 {
		t.Fatalf("a cancelled run must record cancelled items: %+v", result.Counts)
	}
}

// TestConcurrencyQuota limits how many files the runner hands to the engine.
func TestConcurrencyQuota(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	for index := 0; index < 9; index++ {
		writeFile(t, filepath.Join(source, string(rune('a'+index))+".txt"), "payload")
	}
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	watcher := &spy{Client: built}
	runner, rec := testRunner(t, watcher, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	rec.concurrency = 3
	if _, err := rec.run(context.Background(), runner, 11); err != nil {
		t.Fatalf("run: %v", err)
	}
	_, copies, peak := watcher.counts()
	if copies != 9 {
		t.Fatalf("copies = %d, want 9", copies)
	}
	if peak > 3 {
		t.Fatalf("peak parallelism = %d, quota is 3", peak)
	}
}

func copiesOf(items []Item) int {
	count := 0
	for _, item := range items {
		if item.Status == StatusSuccess && !item.IsPath && (item.Type == TypeCopy || item.Type == TypeMove) {
			count++
		}
	}
	return count
}

func failedItems(items []Item) []Item {
	out := make([]Item, 0, 1)
	for _, item := range items {
		if item.Status == StatusFailed {
			out = append(out, item)
		}
	}
	return out
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func describe(items []Item) string {
	out := ""
	for _, item := range items {
		code := ""
		if item.Reason != nil {
			code = " " + item.Reason.Code
		}
		detail := ""
		if item.ErrMsg != nil {
			detail = " " + *item.ErrMsg
		}
		out += joined([]string{item.Name(), itoa(int64(item.Status)), itoa(int64(item.Type)) + code + detail}) + "; "
	}
	return out
}

var _ = errors.Is
