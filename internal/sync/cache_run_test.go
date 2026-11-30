package sync

import (
	"context"
	"path/filepath"
	"testing"
)

// TestSourceCacheHitOnSecondRun proves the wiring: the second run answers the
// source listing from the cache, and a full sync never does.
func TestSourceCacheHitOnSecondRun(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "a.txt"), "a")
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	watcher := &spy{Client: built}
	runner, rec := testRunner(t, watcher, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodAddOnly, UseCacheS: true, UseCacheT: true})
	if _, err := rec.run(context.Background(), runner, 30); err != nil {
		t.Fatalf("first run: %v", err)
	}
	firstLists := watcher.listCalls
	if firstLists == 0 {
		t.Fatal("the first run must list the source")
	}
	if _, err := rec.run(context.Background(), runner, 31); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if watcher.listCalls != firstLists {
		t.Fatalf("expected both listings to hit the cache, list calls went %d -> %d", firstLists, watcher.listCalls)
	}
	fullTarget := t.TempDir()
	fullClient := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", fullTarget))
	fullSpy := &spy{Client: fullClient}
	fullRunner, fullRec := testRunner(t, fullSpy, Job{ID: 2, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodFullSync, UseCacheS: true})
	if _, err := fullRec.run(context.Background(), fullRunner, 32); err != nil {
		t.Fatalf("full run: %v", err)
	}
	before := fullSpy.listCalls
	if _, err := fullRec.run(context.Background(), fullRunner, 33); err != nil {
		t.Fatalf("second full run: %v", err)
	}
	if fullSpy.listCalls == before {
		t.Fatal("a full sync must list the source again instead of trusting the cache")
	}
}
