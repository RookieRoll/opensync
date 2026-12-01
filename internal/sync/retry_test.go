package sync

import (
	"context"
	"os"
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
	runner, rec := testRunner(t, flaky, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	result, err := rec.run(context.Background(), runner, 9)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskPartial {
		t.Fatalf("status = %d, want partial: %v", result.Status, describe(result.Items))
	}
	if rec.statusOf(9) != TaskPartial {
		t.Fatalf("stored status = %d", rec.statusOf(9))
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
	retryRunner, retryRec := testRunner(t, built, Job{ID: 1, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	retryResult, err := retryRec.retry(context.Background(), retryRunner, 9, failed)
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
		runner, rec := testRunner(t, client, job)
		if testCase.name == "delete not allowed" {
			runner.Job.Method = MethodAddOnly
		}
		if _, err := rec.retry(context.Background(), runner, 73, []Item{testCase.item}); err != nil {
			t.Fatalf("%s: retry: %v", testCase.name, err)
		}
		if rec.retryStatus(testCase.item.ID) != StatusFailed {
			t.Fatalf("%s: retry status = %d", testCase.name, rec.retryStatus(testCase.item.ID))
		}
		reason := rec.retryReason(testCase.item.ID)
		if reason == nil || reason.Code != testCase.want {
			t.Fatalf("%s: reason = %v, want %s", testCase.name, reason, testCase.want)
		}
	}
}

// retry executes one retry run and records the outcome per retried row id.
func (r *recorder) retry(ctx context.Context, runner *Runner, taskID int64, items []Item) (Result, error) {
	if r.retries == nil {
		r.retries = map[int64]retryOutcome{}
	}
	result, err := runner.Retry(ctx, r.task(taskID), items)
	if err != nil {
		return result, err
	}
	r.mutex.Lock()
	r.status = result.Status
	if r.statusByID == nil {
		r.statusByID = map[int64]int{}
	}
	r.statusByID[taskID] = result.Status
	r.items = append([]Item(nil), result.Items...)
	for _, item := range result.Items {
		if item.ID == 0 {
			continue
		}
		outcome := r.retries[item.ID]
		outcome.Status = item.Status
		outcome.Reason = item.Reason
		r.retries[item.ID] = outcome
	}
	r.mutex.Unlock()
	return result, nil
}

// TestMoveRetryStillRefusesExistingTarget keeps the refused move a failure: the
// retry runs the same guard and reports the source untouched.
func TestMoveRetryStillRefusesExistingTarget(t *testing.T) {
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
	failed := failedItems(result.Items)
	if len(failed) != 1 {
		t.Fatalf("failed items = %v", describe(failed))
	}
	failed[0].ID = 77
	retryRunner, retryRec := testRunner(t, client, Job{ID: 3, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodMove})
	if _, err := retryRec.retry(context.Background(), retryRunner, 23, failed); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if status := retryRec.retryStatus(77); status != StatusFailed {
		t.Fatalf("retry status = %d, want failed", status)
	}
	reason := retryRec.retryReason(77)
	if reason == nil || reason.Code != CodeMoveTargetExists {
		t.Fatalf("retry reason = %v", reason)
	}
	if !exists(filepath.Join(source, "same.txt")) {
		t.Fatal("a refused retry must keep the source file")
	}
}

func TestRetryDeleteRechecksCurrentSourceAndTarget(t *testing.T) {
	for _, tc := range []struct {
		name           string
		source, target string
		want           string
	}{
		{"empty source", "", "old", CodeSourceEmptyProtect},
		{"source returned", "candidate", "old", "file_retry_source_conflict"},
		{"changed target", "keep", "replacement", "file_retry_target_size_changed"},
		{"now directory", "keep", "/", "file_retry_target_directory"},
		{"unchanged extra", "keep", "old", ""},
		{"already absent", "keep", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, dst := t.TempDir(), t.TempDir()
			if tc.source != "" {
				writeFile(t, filepath.Join(src, tc.source), "x")
			}
			target := filepath.Join(dst, "candidate")
			if tc.target == "/" {
				if err := os.Mkdir(target, 0700); err != nil {
					t.Fatal(err)
				}
			} else if tc.target != "" {
				writeFile(t, target, tc.target)
			}
			client := newEngine(t, localMount(t, 1, "src", src), localMount(t, 2, "dst", dst))
			runner, rec := testRunner(t, client, Job{SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
			item := Item{ID: 12, Type: TypeDelete, DstPath: text("/dst/"), FileName: text("candidate"), FileSize: number(3)}
			_, err := rec.retry(context.Background(), runner, 18, []Item{item})
			if err != nil {
				t.Fatal(err)
			}
			reason := rec.retryReason(12)
			if tc.want != "" {
				if reason == nil || reason.Code != tc.want || !exists(target) {
					t.Fatalf("reason=%v exists=%v", reason, exists(target))
				}
			} else if reason != nil || exists(target) {
				t.Fatalf("reason=%v exists=%v", reason, exists(target))
			}
		})
	}
}
