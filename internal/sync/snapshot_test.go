package sync

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"opensync/internal/engine"
	"opensync/internal/storage"
)

func timeAt(seconds int64) time.Time { return time.Unix(seconds, 0) }

func TestOpenListUpgradeKeepsUnchangedFilesOutOfTheCopyPlan(t *testing.T) {
	const unchangedTime = "2026-01-03T10:00:00Z"
	const updatedTime = "2026-01-10T10:00:00Z"
	const unchanged = `{"name":"unchanged.mp3","size":123,"modified":"` + unchangedTime + `"}`
	const updated = `{"name":"updated.mp3","size":123,"modified":"` + updatedTime + `"}`
	const added = `{"name":"added.mp3","size":456}`
	mux := http.NewServeMux()
	mux.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"code":200,"data":{"username":"tester"}}`)
	})
	mux.HandleFunc("/api/fs/list", func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Path string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch request.Path {
		case "/src/":
			_, _ = io.WriteString(w, `{"code":200,"data":{"total":3,"content":[`+unchanged+`,`+updated+`,`+added+`]}}`)
		case "/dst/":
			_, _ = io.WriteString(w, `{"code":200,"data":{"total":2,"content":[`+unchanged+`,`+updated+`]}}`)
		default:
			http.NotFound(w, r)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client, err := engine.New(t.Context(), engine.Engine{ID: 2, URL: server.URL, Token: "test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The upgrade changed the prefix of the stored marker, leaving its digest intact.
	migrated := "openlist:" + strings.TrimPrefix(storage.FileFingerprint("alist", "", unchangedTime), "alist:")
	snapshot := Snapshot{Initialized: true, Entries: []Entry{
		{Path: "unchanged.mp3", Size: number(123), Fingerprint: migrated},
		{Path: "updated.mp3", Size: number(123), Fingerprint: migrated},
	}}
	for name, sourceMode := range map[string]int{"full": 0, "incremental": 1} {
		t.Run(name, func(t *testing.T) {
			runner, _ := testRunner(t, client, Job{
				SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodAddOnly,
				SourceMode: sourceMode, UseCacheS: true, UseCacheT: true,
			})
			state := runner.newRun(Task{Snapshot: func() (Snapshot, error) { return snapshot, nil }})
			if err := state.plan(t.Context()); err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, item := range state.pending {
				names = append(names, item.name)
			}
			slices.Sort(names)
			if !slices.Equal(names, []string{"added.mp3", "updated.mp3"}) {
				t.Fatalf("queued copies = %v, want only the added and changed files", names)
			}
			if got, want := state.sourceSnapshot["unchanged.mp3"].Fingerprint, storage.FileFingerprint("openlist", "", unchangedTime); got != want {
				t.Fatalf("new source marker = %q, want %q", got, want)
			}
		})
	}
}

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
	runner, rec := testRunner(t, watcher, Job{ID: 5, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodFullSync, SourceMode: 1})
	first, err := rec.run(context.Background(), runner, 40)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if first.Status != TaskSuccess {
		t.Fatalf("first status = %d: %v", first.Status, describe(first.Items))
	}
	if copies := copiesOf(first.Items); copies != 3 {
		t.Fatalf("first run copied %d files, want 3: %v", copies, describe(first.Items))
	}
	snapshot := rec.snapshotValue()
	if !snapshot.Initialized || len(snapshot.Entries) != 3 {
		t.Fatalf("committed view = %d entries (initialized %v)", len(snapshot.Entries), snapshot.Initialized)
	}
	writeFile(t, filepath.Join(source, "changed.txt"), "version two")
	writeFile(t, filepath.Join(source, "added.txt"), "added")
	if err := removeFile(filepath.Join(source, "gone.txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	second, err := rec.run(context.Background(), runner, 41)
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
	snapshot = rec.snapshotValue()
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
	runner, rec := testRunner(t, client, Job{ID: 6, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodFullSync, SourceMode: 1})
	if _, err := rec.run(context.Background(), runner, 42); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if err := removeFile(filepath.Join(target, "keep.txt")); err != nil {
		t.Fatalf("remove target: %v", err)
	}
	// An incremental run trusts the target: the file stays deleted, which is the
	// documented consequence of a user-visible cache choice.
	if _, err := rec.run(context.Background(), runner, 43); err != nil {
		t.Fatalf("incremental run: %v", err)
	}
	if exists(filepath.Join(target, "keep.txt")) {
		t.Fatal("an incremental run must not scan the target")
	}
	// The configured period has expired, so the next run compares everything.
	runner.Job.FullScanDays = 1
	rec.now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	if _, err := rec.run(context.Background(), runner, 44); err != nil {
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
