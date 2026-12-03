package sync

import (
	"context"
	"os"
	"path/filepath"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"opensync/internal/engine"
	"opensync/internal/openlist"
)

// stuckTasks keeps one named copy in the running state until the run cancels the
// engine task, which is what a real engine looks like while a transfer hangs.
type stuckTasks struct {
	*spy
	mutex     gosync.Mutex
	stickName string
	stuck     map[string]bool
	cancelled map[string]bool
}

func (s *stuckTasks) CopyFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error) {
	id, err := s.spy.CopyFile(ctx, sourceDir, destinationDir, name)
	if err == nil && id != "" && name == s.stickName {
		s.mutex.Lock()
		if s.stuck == nil {
			s.stuck = map[string]bool{}
		}
		s.stuck[id] = true
		s.mutex.Unlock()
	}
	return id, err
}

func (s *stuckTasks) TaskInfo(ctx context.Context, taskID string) (openlist.Task, error) {
	s.mutex.Lock()
	stuck, cancelled := s.stuck[taskID], s.cancelled[taskID]
	s.mutex.Unlock()
	if stuck && !cancelled {
		return openlist.Task{ID: taskID, State: engine.TaskRunning, Status: "copying", Progress: 0.5}, nil
	}
	if cancelled {
		return openlist.Task{ID: taskID, State: engine.TaskCancelled, Status: "cancelled"}, nil
	}
	return s.spy.TaskInfo(ctx, taskID)
}

func (s *stuckTasks) CopyTaskCancel(ctx context.Context, taskID string) error {
	s.mutex.Lock()
	if s.cancelled == nil {
		s.cancelled = map[string]bool{}
	}
	s.cancelled[taskID] = true
	s.mutex.Unlock()
	return nil
}

// TestTaskTimeoutStopsRunAndKeepsFinishedFiles covers the timeout ladder: the run
// stops, the file that already finished stays delivered, the hanging file is not
// reported as a success, and no truncated destination appears.
func TestTaskTimeoutStopsRunAndKeepsFinishedFiles(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "done.txt"), "finished")
	hanging := make([]byte, 4096)
	if err := os.WriteFile(filepath.Join(source, "hanging.bin"), hanging, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	hangingClient := &stuckTasks{spy: &spy{Client: built}, stickName: "hanging.bin"}
	runner, rec := testRunner(t, hangingClient, Job{ID: 4, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	rec.timeout = time.Hour
	rec.concurrency = 2
	started := time.Now()
	task := rec.task(90)
	// Advance the task clock only once the fast file has been delivered and
	// the other copy has started, independent of filesystem or scheduler speed.
	var delivered atomic.Bool
	task.Report = func(item Item) error {
		err := rec.report(item)
		if err == nil && item.Name() == "done.txt" && item.Status == StatusSuccess {
			delivered.Store(true)
		}
		return err
	}
	task.Now = func() time.Time {
		hangingClient.mutex.Lock()
		running := len(hangingClient.stuck) > 0
		hangingClient.mutex.Unlock()
		if running && delivered.Load() {
			return started.Add(task.Timeout)
		}
		return started
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := runner.Run(ctx, task)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("the timeout must end the run promptly, took %s", elapsed)
	}
	if result.Status != TaskTimeout {
		t.Fatalf("status = %d, want timeout 5: %v", result.Status, describe(result.Items))
	}
	if got := readFile(t, filepath.Join(target, "done.txt")); got != "finished" {
		t.Fatalf("a finished file must stay delivered, got %q", got)
	}
	hangingItem := itemNamed(result.Items, "hanging.bin")
	if hangingItem == nil {
		t.Fatalf("the hanging file must be recorded: %v", describe(result.Items))
	}
	if hangingItem.Status == StatusSuccess {
		t.Fatalf("a timed-out transfer must not be reported as a success: %v", describe(result.Items))
	}
	if hangingItem.Status != StatusCancelled && hangingItem.Status != StatusFailed {
		t.Fatalf("hanging status = %d", hangingItem.Status)
	}
	// A cancelled transfer must leave either no file or a complete one.
	if info, err := os.Stat(filepath.Join(target, "hanging.bin")); err == nil {
		if info.Size() != int64(len(hanging)) {
			t.Fatalf("a cancelled transfer left %d bytes of a %d byte file", info.Size(), len(hanging))
		}
	}
	// Report and Result must agree: every success the run returns was reported, and
	// every reported record appears in the result.
	reported := map[string]int{}
	for _, item := range rec.reportedItems() {
		reported[item.Name()] = item.Status
	}
	for _, item := range result.Items {
		if item.Status != StatusSuccess || item.IsPath {
			continue
		}
		if status, ok := reported[item.Name()]; !ok || status != item.Status {
			t.Fatalf("%q is a success in the result but was not reported as one", item.Name())
		}
	}
	for name := range reported {
		if itemNamed(result.Items, name) == nil {
			t.Fatalf("%q was reported but is missing from the result", name)
		}
	}
}

func itemNamed(items []Item, name string) *Item {
	for index := range items {
		if items[index].Name() == name && !items[index].IsPath {
			return &items[index]
		}
	}
	return nil
}
