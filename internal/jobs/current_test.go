package jobs

import (
	"reflect"
	"testing"

	"opensync/internal/repository"
)

func TestCurrentSummaryAndStatusTabs(t *testing.T) {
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
	for status, want := range map[int64][]map[string]any{2: items[1:2], 7: items[2:3], -1: items[3:], 0: {}} {
		if got := currentStatusItems(items, status); !reflect.DeepEqual(got, want) {
			t.Errorf("status %d: got %v, want %v", status, got, want)
		}
	}
}
