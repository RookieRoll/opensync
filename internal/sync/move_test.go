package sync

import (
	"context"
	"path/filepath"
	"testing"

	"opensync/internal/openlist"
)

// TestMoveDeletesSourceAfterVerification is a real move between two temporary
// directories: every target copy is re-read, the source metadata is re-read, and
// only then is the source file removed. Emptied source directories go too.
func TestMoveDeletesSourceAfterVerification(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "one.txt"), "one")
	writeFile(t, filepath.Join(source, "sub", "two.txt"), "two")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	runner, rec := testRunner(t, client, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodMove})
	result, err := rec.run(context.Background(), runner, 20)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskSuccess {
		t.Fatalf("status = %d: %v", result.Status, describe(result.Items))
	}
	if exists(filepath.Join(source, "one.txt")) || exists(filepath.Join(source, "sub", "two.txt")) {
		t.Fatal("a verified move must remove the delivered source files")
	}
	if exists(filepath.Join(source, "sub")) {
		t.Fatal("an emptied source directory must be removed")
	}
	if got := readFile(t, filepath.Join(target, "one.txt")); got != "one" {
		t.Fatalf("one.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(target, "sub", "two.txt")); got != "two" {
		t.Fatalf("sub/two.txt = %q", got)
	}
}

// TestMoveKeepsSourceWhenTargetVerifyFails refuses the delete when the target
// copy does not read back with the expected size.
func TestMoveKeepsSourceWhenTargetVerifyFails(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "keep.txt"), "keep")
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	broken := &spy{Client: built, onDetail: func(directory, name string) (*openlist.Detail, error) {
		if directory == "/dst/" && name == "keep.txt" {
			size := int64(999)
			return &openlist.Detail{Name: name, Size: &size}, nil
		}
		return nil, nil
	}}
	runner, rec := testRunner(t, broken, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodMove})
	result, err := rec.run(context.Background(), runner, 21)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskPartial {
		t.Fatalf("status = %d: %v", result.Status, describe(result.Items))
	}
	if !exists(filepath.Join(source, "keep.txt")) {
		t.Fatal("a failed target verification must keep the source file")
	}
	if found := codes(result.Items); !contains(found, CodeMoveTargetVerifyFailed) {
		t.Fatalf("expected %s, records = %v", CodeMoveTargetVerifyFailed, describe(result.Items))
	}
}

// TestMoveKeepsSourceWhenSourceChanged refuses the delete when the source file no
// longer matches the version that was copied.
func TestMoveKeepsSourceWhenSourceChanged(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "edit.txt"), "original")
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	changed := &spy{Client: built, onDetail: func(directory, name string) (*openlist.Detail, error) {
		if directory == "/src/" && name == "edit.txt" {
			size := int64(4096)
			return &openlist.Detail{Name: name, Size: &size, Fingerprint: "changed"}, nil
		}
		return nil, nil
	}}
	runner, rec := testRunner(t, changed, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodMove})
	result, err := rec.run(context.Background(), runner, 22)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !exists(filepath.Join(source, "edit.txt")) {
		t.Fatal("a source that changed during the move must be kept")
	}
	if found := codes(result.Items); !contains(found, CodeSourceChangedDuringMove) {
		t.Fatalf("expected %s, records = %v", CodeSourceChangedDuringMove, describe(result.Items))
	}
}

// TestMoveRefusesExistingTargetName keeps the frozen move rule: an existing target
// name is refused, never overwritten, so the source stays and the retry keeps
// failing until the target is cleared by hand.
func TestMoveRefusesExistingTargetName(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "same.txt"), "same")
	writeFile(t, filepath.Join(target, "same.txt"), "same")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	runner, rec := testRunner(t, client, Job{ID: 3, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodMove})
	result, err := rec.run(context.Background(), runner, 23)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskPartial {
		t.Fatalf("status = %d: %v", result.Status, describe(result.Items))
	}
	if found := codes(result.Items); !contains(found, CodeMoveTargetExists) {
		t.Fatalf("expected %s, records = %v", CodeMoveTargetExists, describe(result.Items))
	}
	if !exists(filepath.Join(source, "same.txt")) {
		t.Fatal("a refused move must keep the source file")
	}
	if got := readFile(t, filepath.Join(target, "same.txt")); got != "same" {
		t.Fatalf("the target file must be untouched, got %q", got)
	}
}
