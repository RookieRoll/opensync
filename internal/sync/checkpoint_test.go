package sync

import (
	"errors"
	"testing"
)

func TestCheckpointRequiresAllDestinations(t *testing.T) {
	wantErr := errors.New("write failed")
	calls := 0
	entry := Entry{Path: "dir/file"}
	dir := Entry{Path: "dir", IsDir: true}
	runner := Runner{Job: Job{SourceMode: 1, DstPaths: []string{"/one", "/two"}}}
	state := runner.newRun(Task{Checkpoint: func(rows []Entry) error {
		calls++
		if len(rows) != 2 || rows[0].Path != entry.Path || !rows[1].IsDir {
			t.Fatalf("entries = %v", rows)
		}
		return wantErr
	}})
	state.sourceSnapshot[dir.Path] = dir
	state.checkpoint(entry, "/one/dir")
	state.checkpoint(entry, "/one/dir")
	if calls != 0 {
		t.Fatal("partial delivery advanced snapshot")
	}
	state.checkpoint(entry, "/two/dir")
	if calls != 1 || !errors.Is(state.reportErr, wantErr) {
		t.Fatalf("checkpoint calls=%d error=%v", calls, state.reportErr)
	}
}
