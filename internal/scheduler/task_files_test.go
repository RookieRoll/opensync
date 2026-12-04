package scheduler

import (
	"fmt"
	"testing"

	"opensync/internal/jobs"
	"opensync/internal/repository"
)

func TestTaskFilePagesLiveAndRecorded(t *testing.T) {
	f := newFixture(t, nil)
	job := f.seedJob(t, nil)
	taskID, err := f.store.InsertTask(job.ID, 1700000000, repository.TaskStatusRunning, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.registry.TrackRun(job.ID, taskID, func(error) {})
	state := f.registry.entries[job.ID]
	size := int64(100)
	progress := 25.0
	records := make([]map[string]any, 0, 10002)
	state.mu.Lock()
	for i := 0; i < 10000; i++ {
		item := jobs.Item{FileName: fmt.Sprintf("file-%05d", i), SrcPath: "/source", DstPath: "/target", FileSize: &size, Status: 2}
		state.items[item.Key()] = item
		records = append(records, itemRow(item, taskID))
	}
	running := jobs.Item{FileName: "a-running", SrcPath: "/source", DstPath: "/target", FileSize: &size, Progress: &progress, Status: 1}
	state.items[running.Key()] = running
	deletion := jobs.Item{FileName: "z-delete", SrcPath: "/source", DstPath: "/target", FileSize: &size, Type: 1, Status: 7}
	state.items[deletion.Key()] = deletion
	state.mu.Unlock()
	records = append(records, itemRow(running, taskID), itemRow(deletion, taskID))
	service := jobs.NewTasks(f.store, f.registry)
	check := func(live bool) {
		t.Helper()
		result, err := service.FilePage(map[string]any{"taskId": taskID, "pageNum": 2, "pageSize": 100})
		if err != nil {
			t.Fatal(err)
		}
		rows := result["dataList"].([]map[string]any)
		if len(rows) != 100 || result["count"] != int64(10002) || result["active"] != live {
			t.Fatalf("invalid page: rows=%d count=%v live=%v", len(rows), result["count"], result["active"])
		}
		if rows[0]["fileName"] != "file-00098" {
			t.Fatalf("wrong page boundary: %v", rows[0]["fileName"])
		}
		summary := result["summary"].(map[string]any)
		counts := summary["num"].(map[string]int64)
		sizes := summary["size"].(map[string]int64)
		if counts["success"] != 10000 || counts["running"] != 1 || counts["fail"] != 1 || sizes["fail"] != 0 {
			t.Fatalf("wrong global aggregates: %v %v", counts, sizes)
		}
		filtered, err := service.FilePage(map[string]any{"taskId": taskID, "status": 2, "search": "file-0999", "pageSize": 50})
		if err != nil {
			t.Fatal(err)
		}
		if filtered["count"] != int64(10) || len(filtered["dataList"].([]map[string]any)) != 10 {
			t.Fatalf("wrong search result: %v", filtered["count"])
		}
		if filtered["summary"].(map[string]any)["num"].(map[string]int64)["success"] != 10000 {
			t.Fatal("filter changed global aggregates")
		}
		empty, err := service.FilePage(map[string]any{"taskId": taskID, "search": "%_", "pageSize": 10000})
		if err != nil || empty["count"] != int64(0) || empty["pageSize"] != int64(50) {
			t.Fatalf("literal search/page bound: %v %v", empty, err)
		}
	}
	check(true)
	summary, err := service.FilePage(map[string]any{"taskId": taskID, "summaryOnly": true})
	if err != nil {
		t.Fatal(err)
	}
	if summary["summary"].(map[string]any)["runningDoneSize"] != float64(25) || len(summary["dataList"].([]map[string]any)) != 0 {
		t.Fatal("summary-only progress must cover entire task")
	}
	if err = f.store.UpsertTaskItems(records); err != nil {
		t.Fatal(err)
	}
	// Reporting the same file again must replace it, rather than double-count it.
	if err = f.store.UpsertTaskItems(records[:1]); err != nil {
		t.Fatal(err)
	}
	f.registry.FinishRun(job.ID)
	if err = f.store.SetTaskStatus(taskID, repository.TaskStatusManual, nil, nil); err != nil {
		t.Fatal(err)
	}
	check(false)

}
