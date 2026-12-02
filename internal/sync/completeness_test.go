package sync

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"opensync/internal/openlist"
)

// truncated drops all but keep entries of one directory, the way a remote listing
// that never received its total can come back short.
type truncated struct {
	*spy
	dir  string
	keep int
}

func (t *truncated) FileListDetail(ctx context.Context, value string, useCache int, scanInterval time.Duration,
	spec openlist.Matcher, rootPath string) (map[string]openlist.Detail, error) {
	details, err := t.spy.FileListDetail(ctx, value, useCache, scanInterval, spec, rootPath)
	if err != nil || value != t.dir {
		return details, err
	}
	keys := make([]string, 0, len(details))
	for key := range details {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]openlist.Detail, t.keep)
	for index, key := range keys {
		if index >= t.keep {
			break
		}
		out[key] = details[key]
	}
	return out, nil
}

// TestTruncatedSourceListingDoesNotDeleteTarget is the completeness assumption: a
// full sync must never read a short source listing as "the missing files were
// deleted at the source". The run fails and the target keeps every byte.
func TestTruncatedSourceListingDoesNotDeleteTarget(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		writeFile(t, filepath.Join(source, name), name)
	}
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	runner, rec := testRunner(t, built, Job{ID: 12, SrcPath: "/src", DstPaths: []string{"/dst"},
		Method: MethodFullSync, SourceMode: 1, FullScanDays: 1})
	first, err := rec.run(context.Background(), runner, 80)
	if err != nil || first.Status != TaskSuccess {
		t.Fatalf("first run: %v %d", err, first.Status)
	}
	// The next run is due for a full comparison, and the source now lists one entry.
	runner.Client = &truncated{spy: &spy{Client: built}, dir: "/src/", keep: 1}
	rec.now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	second, err := rec.run(context.Background(), runner, 81)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if second.Status != TaskFailed {
		t.Fatalf("status = %d, want failed: %v", second.Status, describe(second.Items))
	}
	if found := codes(second.Items); !contains(found, CodeSourceListingIncomplete) {
		t.Fatalf("expected %s, records = %v", CodeSourceListingIncomplete, describe(second.Items))
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		if _, err := os.Stat(filepath.Join(target, name)); err != nil {
			t.Fatalf("a short source listing must not delete %s: %v", name, err)
		}
	}
	// The incremental path diffs against the same committed view, so a short scan
	// must be refused there too instead of turning into mass deletion.
	rec.now = time.Now
	third, err := rec.run(context.Background(), runner, 82)
	if err != nil {
		t.Fatalf("incremental run: %v", err)
	}
	if third.Status != TaskFailed {
		t.Fatalf("incremental status = %d, want failed: %v", third.Status, describe(third.Items))
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		if _, err := os.Stat(filepath.Join(target, name)); err != nil {
			t.Fatalf("an incremental scan must not delete %s: %v", name, err)
		}
	}
}
