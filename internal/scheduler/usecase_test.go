package scheduler

import (
	"context"
	"io"
	"log"
	"path/filepath"
	"testing"

	"opensync/internal/auth"
	"opensync/internal/jobs"
	"opensync/internal/repository"
)

// These tests exercise the job use cases (internal/jobs) against the real
// scheduler; they live here because the scheduler package already imports both
// sides, which keeps the dependency direction one-way.

func newStore(t *testing.T) *repository.Store {
	t.Helper()
	store, err := repository.Open(filepath.Join(t.TempDir(), "taoSync.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := repository.Migrate(store.DB(), "pw", "RANDOM", auth.HashPasswordDefault); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return store
}

func newScheduler(t *testing.T, store *repository.Store) *Registry {
	t.Helper()
	return New(Options{Store: store, Runner: &noopRunner{}, Clock: RealClock{},
		Logger: log.New(io.Discard, "", 0)})
}

type noopRunner struct{}

func (noopRunner) Run(ctx context.Context, ticket jobs.Ticket) (jobs.Result, error) {
	return jobs.Result{}, nil
}

// TestGroupNameValidation covers jobGroups.normalizeGroupName.
func TestGroupNameValidation(t *testing.T) {
	cases := []struct {
		value any
		want  string
		err   bool
	}{
		{"Group A", "Group A", false},
		{"  spaced  ", "spaced", false},
		{"", "", true},
		{"   ", "", true},
		{42, "", true},
		{nil, "", true},
		{"a\tb", "", true},
	}
	for _, tc := range cases {
		got, err := jobs.NormalizeGroupName(tc.value)
		if tc.err {
			if err == nil {
				t.Errorf("jobs.NormalizeGroupName(%#v) accepted an invalid name", tc.value)
			}
			continue
		}
		if err != nil {
			t.Errorf("jobs.NormalizeGroupName(%#v) failed: %v", tc.value, err)
			continue
		}
		if got != tc.want {
			t.Errorf("jobs.NormalizeGroupName(%#v) = %q, want %q", tc.value, got, tc.want)
		}
	}
	// The frozen limit is 64 characters.
	long := make([]byte, 65)
	for i := range long {
		long[i] = 'a'
	}
	if _, err := jobs.NormalizeGroupName(string(long)); err == nil {
		t.Error("a 65-character name was accepted")
	}
	if _, err := jobs.NormalizeGroupName(string(long[:64])); err != nil {
		t.Errorf("a 64-character name was rejected: %v", err)
	}
}

// TestGroupIdAndJobIdValidation covers the numeric coercion rules.
func TestGroupIdAndJobIdValidation(t *testing.T) {
	if id, err := jobs.NormalizeGroupID("12", true); err != nil || id == nil || *id != 12 {
		t.Fatalf("numeric string = %v %v", id, err)
	}
	if id, err := jobs.NormalizeGroupID(nil, true); err != nil || id != nil {
		t.Fatalf("nil = %v %v", id, err)
	}
	for _, bad := range []any{0, -1, "0", "abc", true, 1.5} {
		if _, err := jobs.NormalizeGroupID(bad, false); err == nil {
			t.Errorf("jobs.NormalizeGroupID(%#v) accepted an invalid id", bad)
		}
	}
	if ids, err := jobs.NormalizeJobIDs([]any{int64(3), float64(3), "2"}, false); err != nil || len(ids) != 2 {
		t.Fatalf("ids = %v %v", ids, err)
	}
	if _, err := jobs.NormalizeJobIDs([]any{}, false); err == nil {
		t.Error("an empty job list was accepted where it is required")
	}
	if ids, err := jobs.NormalizeJobIDs([]any{}, true); err != nil || len(ids) != 0 {
		t.Fatalf("empty allowed = %v %v", ids, err)
	}
}

// TestFileSizeAndSourceMode covers the jobService normalizers.
func TestFileSizeAndSourceMode(t *testing.T) {
	if size, err := jobs.NormalizeFileSize("1024"); err != nil || size == nil || *size != 1024 {
		t.Fatalf("numeric string = %v %v", size, err)
	}
	if size, err := jobs.NormalizeFileSize(nil); err != nil || size != nil {
		t.Fatalf("nil = %v %v", size, err)
	}
	var beyondMax int64 = repository.MaxSQLiteInteger
	beyondMax++
	for _, bad := range []any{true, -1, "-1", "1.5", 1.5, "", beyondMax} {
		if _, err := jobs.NormalizeFileSize(bad); err == nil {
			t.Errorf("jobs.NormalizeFileSize(%#v) accepted an invalid size", bad)
		}
	}
	for _, tc := range []struct {
		value any
		want  int64
	}{
		{nil, 0}, {true, 1}, {false, 0}, {float64(1), 1}, {"0", 0}, {"1", 1},
	} {
		got, err := jobs.NormalizeSourceMode(tc.value)
		if err != nil || got != tc.want {
			t.Errorf("jobs.NormalizeSourceMode(%#v) = %d %v, want %d", tc.value, got, err, tc.want)
		}
	}
	if _, err := jobs.NormalizeSourceMode(float64(2)); err == nil {
		t.Error("sourceMode 2 was accepted")
	}
}

// TestPathOverlapRules covers the virtual-path guards.
func TestPathOverlapRules(t *testing.T) {
	overlapping := []struct{ source, target string }{
		{"/a/", "/a/"},
		{"/a/", "/a/b/"},
		{"/a/b/", "/a/"},
		{"/A/", "/a/"},
		{"\\a\\", "/a/b"},
	}
	for _, tc := range overlapping {
		if err := jobs.ValidateJobPaths(tc.source, []string{tc.target}, nil); err == nil {
			t.Errorf("%q and %q did not overlap", tc.source, tc.target)
		}
	}
	safe := []struct{ source, target string }{
		{"/a/", "/b/"},
		{"/a/", "/ab/"},
	}
	for _, tc := range safe {
		if err := jobs.ValidateJobPaths(tc.source, []string{tc.target}, nil); err != nil {
			t.Errorf("%q and %q were reported as overlapping: %v", tc.source, tc.target, err)
		}
	}
	if err := jobs.ValidateJobPaths("/src/", []string{"/a/", "/a/b/"}, nil); err == nil {
		t.Error("two overlapping destinations were accepted")
	}
}

// TestCleanJobInput covers the defaults and the blank-string rule.
func TestCleanJobInput(t *testing.T) {
	job := map[string]any{
		"srcPath": "/src/", "dstPath": "/dst/", "remark": "   ", "exclude": "a : b , c",
		"isCron": int64(2), "enable": int64(0), "minFileSize": "10", "maxFileSize": nil,
		"sourceMode": nil, "groupId": nil,
	}
	if err := jobs.CleanJobInput(job, nil); err != nil {
		t.Fatalf("clean: %v", err)
	}
	if job["remark"] != nil {
		t.Errorf("blank remark = %#v, want nil", job["remark"])
	}
	if enable, _ := job["enable"].(int64); enable != 1 {
		t.Errorf("a manual-only job kept enable = %#v", job["enable"])
	}
	// A numeric string is not the number, so the frozen strict comparison skips it.
	sparse := map[string]any{"isCron": "2", "enable": int64(0)}
	if err := jobs.CleanJobInput(sparse, nil); err != nil {
		t.Fatalf("clean sparse: %v", err)
	}
	if enable, _ := sparse["enable"].(int64); enable != 0 {
		t.Errorf("a string isCron triggered the manual-job rule: %#v", sparse["enable"])
	}
	if job["exclude"] != "a:b , c" && job["exclude"] != "a:b, c" {
		t.Errorf("exclude = %#v", job["exclude"])
	}
	if size, ok := job["minFileSize"].(int64); !ok || size != 10 {
		t.Errorf("minFileSize = %#v", job["minFileSize"])
	}

	bad := map[string]any{"srcPath": "/src/", "dstPath": "/src/", "isCron": int64(0), "enable": int64(1)}
	if err := jobs.CleanJobInput(bad, nil); err == nil {
		t.Error("a source/target overlap was accepted")
	}
	bounds := map[string]any{"minFileSize": int64(10), "maxFileSize": int64(5), "isCron": int64(0), "enable": int64(1)}
	if err := jobs.CleanJobInput(bounds, nil); err == nil {
		t.Error("an inverted size range was accepted")
	}
}

// TestJobLifecycle covers create, list, edit, pause, continue and delete.
func TestJobLifecycle(t *testing.T) {
	store := newStore(t)
	registry := newScheduler(t, store)
	svc := jobs.New(store, registry)

	created, err := svc.AddJob(map[string]any{
		"srcPath": "/src/", "dstPath": "/dst/", "openlistId": int64(1), "method": int64(1),
		"interval": int64(30), "isCron": int64(0), "enable": int64(1), "sourceMode": int64(0), "remark": "first",
	})
	if err != nil {
		t.Fatalf("add job: %v", err)
	}
	jobID := created["id"].(int64)

	// A duplicate (srcPath,dstPath,openlistId) is rejected with same_exists.
	if _, err := svc.AddJob(map[string]any{
		"srcPath": "/src/", "dstPath": "/dst/", "openlistId": int64(1), "method": int64(1),
		"interval": int64(30), "isCron": int64(0), "enable": int64(1), "sourceMode": int64(0),
	}); err == nil {
		t.Fatal("a duplicate job was accepted")
	} else if !isKey(err, "same_exists") {
		t.Fatalf("duplicate error = %v", err)
	}

	listed, err := svc.List(map[string]any{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	rows, ok := listed.([]map[string]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("list = %#v", listed)
	}
	if _, has := rows[0]["lastTask"]; !has {
		t.Errorf("lastTask missing from %v", rows[0])
	}

	// Pagination returns the frozen {dataList,count} envelope.
	paged, err := svc.List(map[string]any{"pageSize": int64(1), "pageNum": int64(1)})
	if err != nil {
		t.Fatalf("paged list: %v", err)
	}
	envelope, ok := paged.(map[string]any)
	if !ok || envelope["count"].(int64) != 1 {
		t.Fatalf("paged list = %#v", paged)
	}

	// Editing keeps the id and applies the new interval.
	edited, err := svc.EditJob(map[string]any{
		"id": jobID, "srcPath": "/src/", "dstPath": "/dst/", "openlistId": int64(1),
		"method": int64(1), "interval": int64(45), "isCron": int64(0), "enable": int64(1), "remark": "edited", "sourceMode": int64(0),
	})
	if err != nil {
		t.Fatalf("edit job: %v", err)
	}
	if edited["id"].(int64) != jobID || edited["remark"] != "edited" {
		t.Fatalf("edited = %#v", edited)
	}

	// Pause and continue flip the persisted enable flag.
	if err := svc.PauseJob(jobID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	stored, err := store.JobByID(jobID)
	if err != nil || stored.Enable != 0 {
		t.Fatalf("enable after pause = %d (%v)", stored.Enable, err)
	}
	if err := svc.ContinueJob(jobID); err != nil {
		t.Fatalf("continue: %v", err)
	}
	stored, _ = store.JobByID(jobID)
	if stored.Enable != 1 {
		t.Fatalf("enable after continue = %d", stored.Enable)
	}

	if err := svc.DeleteJob(jobID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.JobByID(jobID); err == nil {
		t.Fatal("the deleted job is still stored")
	}
}

// TestManualOnlyJobRefusesPause covers the frozen guard.
func TestManualOnlyJobRefusesPause(t *testing.T) {
	store := newStore(t)
	registry := newScheduler(t, store)
	svc := jobs.New(store, registry)
	created, err := svc.AddJob(map[string]any{
		"srcPath": "/m/", "dstPath": "/n/", "openlistId": int64(1), "method": int64(0),
		"isCron": int64(2), "enable": int64(1), "sourceMode": int64(0),
	})
	if err != nil {
		t.Fatalf("add manual job: %v", err)
	}
	if err := svc.PauseJob(created["id"].(int64)); !isKey(err, "cannot_disable_manual_job") {
		t.Fatalf("pause manual job = %v", err)
	}
}

// TestGroupCrud covers create, rename, membership and removal through the use case.
func TestGroupCrud(t *testing.T) {
	store := newStore(t)
	registry := newScheduler(t, store)
	svc := jobs.New(store, registry)
	groups := jobs.NewGroups(store, registry)

	job, err := svc.AddJob(map[string]any{
		"srcPath": "/g/", "dstPath": "/h/", "openlistId": int64(1), "method": int64(1),
		"interval": int64(30), "isCron": int64(0), "enable": int64(1), "sourceMode": int64(0),
	})
	if err != nil {
		t.Fatalf("add job: %v", err)
	}
	jobID := job["id"].(int64)

	created, err := groups.Create(map[string]any{"name": "Group A"})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	groupID := created["id"].(int64)
	if _, err := groups.Create(map[string]any{"name": "Group A"}); !isKey(err, "job_group_name_exists") {
		t.Fatalf("duplicate group = %v", err)
	}

	if _, err := groups.AssignJobs(map[string]any{"groupId": groupID, "jobIds": []any{jobID}}); err != nil {
		t.Fatalf("assign: %v", err)
	}
	overview, err := groups.Overview(true)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	list, _ := overview["groups"].([]map[string]any)
	if len(list) != 1 || asInt64(list[0]["jobCount"]) != 1 {
		t.Fatalf("overview = %#v", overview)
	}

	renamed, err := groups.Rename(map[string]any{"id": groupID, "name": "Renamed"})
	if err != nil || renamed["name"] != "Renamed" {
		t.Fatalf("rename = %#v (%v)", renamed, err)
	}

	// setGroupJobs replaces membership and reports the delta.
	changed, err := groups.SetGroupJobs(map[string]any{"id": groupID, "jobIds": []any{}})
	if err != nil {
		t.Fatalf("setGroupJobs: %v", err)
	}
	if removed, _ := changed["removed"].([]int64); len(removed) != 1 || removed[0] != jobID {
		t.Fatalf("setGroupJobs = %#v", changed)
	}

	removal, err := groups.Remove(map[string]any{"id": groupID})
	if err != nil {
		t.Fatalf("remove group: %v", err)
	}
	if removal["ungroupedJobs"].(int) != 0 {
		t.Fatalf("remove payload = %#v", removal)
	}
}

// TestLinkRules covers the link validation and the cycle guard.
func TestLinkRules(t *testing.T) {
	store := newStore(t)
	registry := newScheduler(t, store)
	svc := jobs.New(store, registry)
	links := jobs.NewLinks(store)

	first, err := svc.AddJob(map[string]any{
		"srcPath": "/l1/", "dstPath": "/r1/", "openlistId": int64(1), "method": int64(1),
		"interval": int64(30), "isCron": int64(0), "enable": int64(1), "sourceMode": int64(0),
	})
	if err != nil {
		t.Fatalf("add job: %v", err)
	}
	second, err := svc.AddJob(map[string]any{
		"srcPath": "/l2/", "dstPath": "/r2/", "openlistId": int64(1), "method": int64(1),
		"interval": int64(30), "isCron": int64(0), "enable": int64(1), "sourceMode": int64(0),
	})
	if err != nil {
		t.Fatalf("add job: %v", err)
	}
	a := first["id"].(int64)
	b := second["id"].(int64)

	bad := []map[string]any{
		{"source": a, "targets": []any{}, "condition": "success", "minutes": 0},
		{"source": a, "targets": []any{b}, "condition": "nope", "minutes": 0},
		{"source": a, "targets": []any{b}, "condition": "success", "minutes": -1},
		{"source": a, "targets": []any{b}, "condition": "success", "minutes": 2147483648},
		{"source": 0, "targets": []any{b}, "condition": "success", "minutes": 0},
	}
	for _, req := range bad {
		if _, err := links.Create(req); err == nil {
			t.Errorf("invalid link %v was accepted", req)
		}
	}

	linkID, err := links.Create(map[string]any{"source": a, "targets": []any{b}, "condition": "success", "minutes": 5})
	if err != nil {
		t.Fatalf("create link: %v", err)
	}
	if _, err := links.Create(map[string]any{"source": b, "targets": []any{a}, "condition": "success", "minutes": 0}); !isKey(err, "link_cycle") {
		t.Fatalf("cycle = %v", err)
	}

	overview, err := links.Overview()
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	rules, _ := overview["rules"].([]any)
	if len(rules) != 1 {
		t.Fatalf("rules = %#v", overview)
	}

	if err := links.Update(map[string]any{"id": linkID, "source": a, "targets": []any{b},
		"condition": "finished", "minutes": 9}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := links.Remove(linkID); err != nil {
		t.Fatalf("remove: %v", err)
	}
}

// TestReasonRendering proves only typed reasons are translated.
func TestReasonRendering(t *testing.T) {
	errMsg, reason := jobs.StoredReason(&jobs.ValidationError{Key: "source_target_overlap"})
	if errMsg != nil || reason == nil || *reason != `["source_target_overlap"]` {
		t.Fatalf("stored = %v %v", errMsg, reason)
	}
	verbatim, reason := jobs.StoredReason("engine said: boom")
	if reason != nil || verbatim == nil || *verbatim != "engine said: boom" {
		t.Fatalf("verbatim = %v %v", verbatim, reason)
	}
	row := map[string]any{"retryReason": `["source_target_overlap"]`, "errMsg": nil}
	jobs.RenderReason(row)
	if _, has := row["retryReason"]; has {
		t.Error("retryReason was not removed")
	}
	if text, _ := row["errMsg"].(string); text == "" {
		t.Error("the reason was not rendered")
	}
}

func isKey(err error, key string) bool {
	if err == nil {
		return false
	}
	var typed *jobs.ValidationError
	if ok := asValidation(err, &typed); ok {
		return typed.Key == key
	}
	return err.Error() == key
}

func asValidation(err error, target **jobs.ValidationError) bool {
	typed, ok := err.(*jobs.ValidationError)
	if ok {
		*target = typed
	}
	return ok
}
