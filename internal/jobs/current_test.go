package jobs

import (
	"reflect"
	"testing"
	"time"

	"opensync/internal/repository"
)

func TestCurrentSummaryExcludesQueueTime(t *testing.T) {
	now := time.Now().Unix()
	started := now - 10
	task := repository.TaskRow{CreateTime: now - 610, RunTime: &started, Status: repository.TaskStatusRunning}
	summary := currentSummary(task, nil)
	if duration := summary["duration"].(int64); duration < 10 || duration > 11 {
		t.Fatalf("running duration includes queue time: %v", duration)
	}
	task.Status = repository.TaskStatusWaiting
	if duration := currentSummary(task, nil)["duration"]; duration != int64(0) {
		t.Fatalf("waiting task accumulated execution time: %v", duration)
	}
}

func TestCurrentSummaryCounts(t *testing.T) {
	items := []map[string]any{
		{"status": 1, "fileSize": 17, "type": 0},
		{"status": 2, "fileSize": 9, "type": 1},
		{"status": 7, "fileSize": 13, "type": 0},
		{"status": 3, "fileSize": nil},
	}
	summary := currentSummary(repository.TaskRow{ID: 1}, items)
	if got := summary["size"]; !reflect.DeepEqual(got, map[string]int64{"wait": 0, "running": 17, "success": 0, "fail": 13, "other": 0}) {
		t.Fatalf("sizes = %v", got)
	}
	if got := summary["num"]; !reflect.DeepEqual(got, map[string]int{"wait": 0, "running": 1, "success": 1, "fail": 1, "other": 1}) {
		t.Fatalf("counts = %v", got)
	}
	if !reflect.DeepEqual(summary["doingTask"], items[:1]) {
		t.Fatalf("running items = %v", summary["doingTask"])
	}
}
