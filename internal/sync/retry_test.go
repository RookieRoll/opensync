package sync

import (
	"context"
	"path/filepath"
	"testing"
)

// TestPartialFailureRecordsAndRetries keeps the failed file as a retry item and
// re-runs only that file.
func TestPartialFailureRecordsAndRetries(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "a.txt"), "aa")
	writeFile(t, filepath.Join(source, "b.txt"), "bb")
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	flaky := &spy{Client: built, failNames: map[string]int{"b.txt": 1}}
	runner, store := testRunner(t, flaky, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	result, err := runner.Run(context.Background(), 9)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskPartial {
		t.Fatalf("status = %d, want partial: %v", result.Status, describe(result.Items))
	}
	if store.TaskStatus(9) != TaskPartial {
		t.Fatalf("stored status = %d", store.TaskStatus(9))
	}
	if !exists(filepath.Join(target, "a.txt")) {
		t.Fatal("the healthy file must be delivered")
	}
	if exists(filepath.Join(target, "b.txt")) {
		t.Fatal("the failed file must not appear")
	}
	failed := failedItems(result.Items)
	if len(failed) != 1 || failed[0].Name() != "b.txt" {
		t.Fatalf("failed items = %v", describe(failed))
	}
	failed[0].ID = 42
	retryRunner, _ := testRunner(t, built, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	retryResult, err := retryRunner.Retry(context.Background(), 9, failed)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got := readFile(t, filepath.Join(target, "b.txt")); got != "bb" {
		t.Fatalf("retried b.txt = %q", got)
	}
	if retryResult.Counts.Success != 1 || retryResult.Counts.Fail != 0 {
		t.Fatalf("retry counts = %+v", retryResult.Counts)
	}
	if copies := copiesOf(retryResult.Items); copies != 1 {
		t.Fatalf("retry copied %d files, want 1: %v", copies, describe(retryResult.Items))
	}
}

// TestRetryRejections covers the frozen retry guards: a stale record cannot touch
// a file the job no longer owns or no longer includes.
func TestRetryRejections(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "ok.txt"), "ok")
	writeFile(t, filepath.Join(source, "skip.tmp"), "tmp")
	client := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	job := Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync, Exclude: ParseExclude("*.tmp")}
	cases := []struct {
		name string
		item Item
		want string
	}{
		{"invalid name", Item{ID: 1, SrcPath: text("/src/"), DstPath: text("/dst/"), FileName: text("../evil"), Type: TypeCopy}, CodeFileRetryInvalidName},
		{"delete not allowed", Item{ID: 2, DstPath: text("/dst/"), FileName: text("ok.txt"), Type: TypeDelete}, CodeFileRetryDeleteNotAllow},
		{"outside the source", Item{ID: 3, SrcPath: text("/other/"), DstPath: text("/dst/"), FileName: text("ok.txt"), Type: TypeCopy}, CodeFileRetrySourceChanged},
		{"escaping path", Item{ID: 4, SrcPath: text("/src/../../x/"), DstPath: text("/dst/"), FileName: text("ok.txt"), Type: TypeCopy}, CodeFileRetryInvalidPath},
		{"excluded", Item{ID: 5, SrcPath: text("/src/"), DstPath: text("/dst/"), FileName: text("skip.tmp"), Type: TypeCopy}, CodeFileRetryExcluded},
		{"wrong destination", Item{ID: 6, SrcPath: text("/src/"), DstPath: text("/elsewhere/"), FileName: text("ok.txt"), Type: TypeCopy}, CodeFileRetryWrongDst},
		{"missing source", Item{ID: 7, SrcPath: text("/src/"), DstPath: text("/dst/"), FileName: text("vanished.txt"), Type: TypeCopy}, CodeFileRetrySourceMissing},
	}
	for _, testCase := range cases {
		runner, store := testRunner(t, client, job)
		if testCase.name == "delete not allowed" {
			runner.Job.Method = MethodAddOnly
		}
		if _, err := runner.Retry(context.Background(), 73, []Item{testCase.item}); err != nil {
			t.Fatalf("%s: retry: %v", testCase.name, err)
		}
		if store.RetryStatus(testCase.item.ID) != StatusFailed {
			t.Fatalf("%s: retry status = %d", testCase.name, store.RetryStatus(testCase.item.ID))
		}
		reason := store.RetryReason(testCase.item.ID)
		if reason == nil || reason.Code != testCase.want {
			t.Fatalf("%s: reason = %v, want %s", testCase.name, reason, testCase.want)
		}
	}
}
