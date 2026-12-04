package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"opensync/internal/auth"
	"opensync/internal/config"
	"opensync/internal/repository"
	"opensync/internal/scheduler"
	"opensync/internal/settings"
	"opensync/internal/webfs"
)

// jobFixture is a server with a scheduler, so the job domain is exercised end to
// end through the HTTP contract.
type jobFixture struct {
	*fixture
	registry *scheduler.Registry
}

func newJobFixture(t *testing.T) *jobFixture {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(config.Options{DataDir: filepath.Join(dir, "data"), Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if err := ensureDataDir(cfg); err != nil {
		t.Fatalf("data dir: %v", err)
	}
	store, err := repository.Open(cfg.DBPath())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := repository.Migrate(store.DB(), cfg.Password(), config.DefaultPassword, auth.HashPasswordDefault); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	hash, err := auth.HashPasswordDefault(testPassword)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := store.Exec("update user_list set passwd=? where userName='admin'", hash); err != nil {
		t.Fatalf("seed password: %v", err)
	}

	catalogue, err := settings.LoadCatalogue(filepath.Join("..", "..", "locales"))
	if err != nil {
		t.Fatalf("load locales: %v", err)
	}
	settings.SetDefaultCatalogue(catalogue)
	previous, err := chdir(dir, t)
	if err != nil {
		t.Fatalf("chdir: %v", err)
	}
	_ = previous

	registry := scheduler.New(scheduler.Options{Store: store, Clock: scheduler.RealClock{},
		Logger: log.New(io.Discard, "", 0)})
	server := New(Deps{
		Config:    cfg,
		Store:     store,
		Languages: settings.NewLanguageStore(catalogue),
		Logger:    log.New(io.Discard, "", 0),
		HTTPS:     NewHTTPSListener(filepath.Join(dir, "data", "https.pem"), cfg.Port(), 8025, nil),
		Static:    webfs.Handler(),
		Scheduler: registry,
	})
	httpServer := newTestServer(t, server.Handler())
	return &jobFixture{&fixture{server: server, store: store, config: cfg, http: httpServer}, registry}
}

// TestJobListAndPagination covers GET /svr/job with and without paging.
func TestJobListAndPagination(t *testing.T) {
	f := newJobFixture(t)
	cookie := f.login(t)

	// An empty database returns an empty list, not an error.
	_, envelope := f.call(t, http.MethodGet, "/svr/job", nil, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("empty list = %v", envelope)
	}
	if rows, ok := envelope["data"].([]any); !ok || len(rows) != 0 {
		t.Fatalf("empty list data = %v", envelope["data"])
	}

	for i, name := range []string{"one", "two", "three"} {
		body := map[string]any{
			"srcPath": "/src" + name + "/", "dstPath": "/dst" + name + "/", "openlistId": 1,
			"method": 1, "interval": 60, "isCron": 0, "enable": 1, "remark": name, "sourceMode": 0,
		}
		if i == 2 {
			body["enable"] = 0
		}
		_, created := f.call(t, http.MethodPost, "/svr/job", body, cookieHeader(cookie))
		if created["code"] != float64(200) {
			t.Fatalf("create %s = %v", name, created)
		}
	}

	_, envelope = f.call(t, http.MethodGet, "/svr/job", nil, cookieHeader(cookie))
	rows, _ := envelope["data"].([]any)
	if len(rows) != 3 {
		t.Fatalf("list returned %d jobs, want 3", len(rows))
	}
	for _, row := range rows {
		job, _ := row.(map[string]any)
		if _, ok := job["lastTask"]; !ok {
			t.Errorf("job %v has no lastTask", job["id"])
		}
	}

	// pageSize/pageNum turn the response into the frozen {dataList,count} envelope.
	_, envelope = f.call(t, http.MethodGet, "/svr/job?pageSize=2&pageNum=1", nil, cookieHeader(cookie))
	paged, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("paged data = %v", envelope["data"])
	}
	if list, _ := paged["dataList"].([]any); len(list) != 2 {
		t.Fatalf("page 1 size = %d, want 2", len(list))
	}
	if paged["count"] != float64(3) {
		t.Fatalf("count = %v, want 3", paged["count"])
	}

	// The second page holds the remaining job.
	_, envelope = f.call(t, http.MethodGet, "/svr/job?pageSize=2&pageNum=2", nil, cookieHeader(cookie))
	paged, _ = envelope["data"].(map[string]any)
	if list, _ := paged["dataList"].([]any); len(list) != 1 {
		t.Fatalf("page 2 size = %d, want 1", len(list))
	}
	_, envelope = f.call(t, http.MethodGet, "/svr/job?pageSize=1&pageNum=1&overview=1&search=tw&enable=1", nil, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("search = %v", envelope)
	}
	paged = envelope["data"].(map[string]any)
	stats := paged["stats"].(map[string]any)
	if paged["count"] != float64(1) || stats["all"] != float64(1) || stats["enabled"] != float64(1) {
		t.Fatalf("search/status counts = %v", paged)
	}
	_, envelope = f.call(t, http.MethodGet, "/svr/job?pageSize=1&pageNum=1&overview=1&search=tw&enable=0", nil, cookieHeader(cookie))
	paged = envelope["data"].(map[string]any)
	if paged["count"] != float64(0) || paged["stats"].(map[string]any)["enabled"] != float64(1) {
		t.Fatalf("status filter changed overview = %v", paged)
	}
}

// TestJobEnablePauseContinue covers the PUT enable/disable branches.
func TestJobEnablePauseContinue(t *testing.T) {
	f := newJobFixture(t)
	cookie := f.login(t)
	_, created := f.call(t, http.MethodPost, "/svr/job", map[string]any{
		"srcPath": "/s/", "dstPath": "/d/", "openlistId": 1, "method": 1,
		"interval": 30, "isCron": 0, "enable": 1, "sourceMode": 0,
	}, cookieHeader(cookie))
	jobID := created["data"].(map[string]any)["id"].(float64)

	// Pause.
	_, envelope := f.call(t, http.MethodPut, "/svr/job", map[string]any{"pause": true, "id": jobID}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("pause = %v", envelope)
	}
	var enable int64
	if err := f.store.DB().QueryRow("select enable from job where id=?", int64(jobID)).Scan(&enable); err != nil {
		t.Fatalf("read enable: %v", err)
	} else if enable != 0 {
		t.Fatalf("enable after pause = %d", enable)
	}

	// A disabled job cannot be started.
	_, envelope = f.call(t, http.MethodPut, "/svr/job", map[string]any{"pause": nil, "id": jobID}, cookieHeader(cookie))
	if envelope["code"] != float64(500) {
		t.Fatalf("running a disabled job = %v", envelope)
	}
	if envelope["msg"] == "" {
		t.Fatal("a disabled job produced an empty message")
	}

	// Continue.
	_, envelope = f.call(t, http.MethodPut, "/svr/job", map[string]any{"pause": false, "id": jobID}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("continue = %v", envelope)
	}
	if err := f.store.DB().QueryRow("select enable from job where id=?", int64(jobID)).Scan(&enable); err != nil {
		t.Fatalf("read enable: %v", err)
	} else if enable != 1 {
		t.Fatalf("enable after continue = %d", enable)
	}
}

// The start response is separate from the eventual transfer failure in history.
func TestManualRunRecordsAFailedTask(t *testing.T) {
	f := newJobFixture(t)
	cookie := f.login(t)
	_, created := f.call(t, http.MethodPost, "/svr/job", map[string]any{
		"srcPath": "/m/", "dstPath": "/n/", "openlistId": 1, "method": 1,
		"interval": 30, "isCron": 0, "enable": 1, "sourceMode": 0,
	}, cookieHeader(cookie))
	jobID := created["data"].(map[string]any)["id"].(float64)

	_, envelope := f.call(t, http.MethodPut, "/svr/job", map[string]any{"pause": nil, "id": jobID}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("manual run = %v", envelope)
	}
	summary, _ := envelope["data"].(map[string]any)
	if summary["started"] != float64(1) {
		t.Fatalf("run summary = %v", summary)
	}
	deadline := time.Now().Add(5 * time.Second)
	for f.registry.ActiveRuns() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("manual task did not finish")
		}
		time.Sleep(time.Millisecond)
	}

	// The task history shows one task, failed with the explicit reason.
	_, envelope = f.call(t, http.MethodGet, "/svr/job?id="+itoaFast(jobID), nil, cookieHeader(cookie))
	history, ok := envelope["data"].([]any)
	if !ok || len(history) != 1 {
		t.Fatalf("task history = %v", envelope["data"])
	}
	task, _ := history[0].(map[string]any)
	if task["status"] != float64(repository.TaskStatusFailed) {
		t.Fatalf("task status = %v, want failed", task["status"])
	}
	if msg, _ := task["errMsg"].(string); msg == "" {
		t.Fatalf("failed task has no reason: %v", task)
	}
}

// TestTaskHistoryAndDetails covers the taskId branch and the item filters.
func TestTaskHistoryAndDetails(t *testing.T) {
	f := newJobFixture(t)
	cookie := f.login(t)
	_, created := f.call(t, http.MethodPost, "/svr/job", map[string]any{
		"srcPath": "/th/", "dstPath": "/td/", "openlistId": 1, "method": 1,
		"interval": 30, "isCron": 0, "enable": 1, "sourceMode": 0,
	}, cookieHeader(cookie))
	jobID := int64(created["data"].(map[string]any)["id"].(float64))

	taskID, err := f.store.InsertTask(jobID, 1700000000, repository.TaskStatusRunning, 0)
	if err != nil {
		t.Fatalf("insert task: %v", err)
	}
	if _, err := f.store.Exec("insert into job_task_item(taskId, srcPath, dstPath, isPath, fileName, fileSize, type, status) "+
		"values (?, '/a', '/b', 0, 'a', 10, 0, 2)", taskID); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	if err := f.store.SetTaskStatus(taskID, repository.TaskStatusPartial, stringPtr("one file failed"), nil); err != nil {
		t.Fatalf("set status: %v", err)
	}

	_, envelope := f.call(t, http.MethodGet, "/svr/job?id="+itoaFast(float64(jobID)), nil, cookieHeader(cookie))
	history, _ := envelope["data"].([]any)
	if len(history) != 1 {
		t.Fatalf("history = %v", envelope["data"])
	}
	task, _ := history[0].(map[string]any)
	if task["allNum"] != float64(1) || task["successNum"] != float64(1) {
		t.Fatalf("counters were not folded in: %v", task)
	}

	_, envelope = f.call(t, http.MethodGet, "/svr/job?taskId="+itoaFast(float64(taskID)), nil, cookieHeader(cookie))
	items, ok := envelope["data"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("task items = %v", envelope["data"])
	}

	// A status filter narrows the same collection.
	_, envelope = f.call(t, http.MethodGet, "/svr/job?taskId="+itoaFast(float64(taskID))+"&status=7", nil, cookieHeader(cookie))
	if rows, _ := envelope["data"].([]any); len(rows) != 0 {
		t.Fatalf("failed-item filter returned %d rows", len(rows))
	}
	// GET query values arrive as strings, including the paging and filter fields.
	_, envelope = f.call(t, http.MethodGet, "/svr/job?taskId="+itoaFast(float64(taskID))+"&files=true&pageNum=1&pageSize=100&status=2&search=a", nil, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("file page = %v", envelope)
	}
	page := envelope["data"].(map[string]any)
	if page["count"] != float64(1) || len(page["dataList"].([]any)) != 1 || page["pageSize"] != float64(100) {
		t.Fatalf("file page = %v", page)
	}
	_, envelope = f.call(t, http.MethodGet, "/svr/job?taskId="+itoaFast(float64(taskID))+"&files=true&pageNum=1&status=7", nil, cookieHeader(cookie))
	page = envelope["data"].(map[string]any)
	if page["count"] != float64(0) || page["summary"].(map[string]any)["num"].(map[string]any)["success"] != float64(1) {
		t.Fatalf("filtered page lost global summary: %v", page)
	}
}

func TestTaskDeletionRemovesHistoryAndProtectsActiveTasks(t *testing.T) {
	f := newJobFixture(t)
	cookie := f.login(t)
	for _, status := range []int64{repository.TaskStatusWaiting, repository.TaskStatusRunning, repository.TaskStatusSuccess} {
		taskID, err := f.store.InsertTask(1, 1700000000, status, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Exec("insert into job_task_item(taskId,fileName,status) values(?,'sample',2)", taskID); err != nil {
			t.Fatal(err)
		}
		_, envelope := f.call(t, http.MethodDelete, "/svr/job", map[string]any{"taskId": taskID}, cookieHeader(cookie))
		var tasks, items int
		if err := f.store.DB().QueryRow("select count(*) from job_task where id=?", taskID).Scan(&tasks); err != nil {
			t.Fatal(err)
		}
		if err := f.store.DB().QueryRow("select count(*) from job_task_item where taskId=?", taskID).Scan(&items); err != nil {
			t.Fatal(err)
		}
		if status < repository.TaskStatusSuccess {
			if envelope["code"] != float64(500) || tasks != 1 || items != 1 {
				t.Fatalf("active task deleted: %v tasks=%d files=%d", envelope, tasks, items)
			}
		} else if envelope["code"] != float64(200) || tasks != 0 || items != 0 {
			t.Fatalf("completed task remains: %v tasks=%d files=%d", envelope, tasks, items)
		} else {
			_, missing := f.call(t, http.MethodGet, "/svr/job?files=true&taskId="+itoaFast(float64(taskID)), nil, cookieHeader(cookie))
			if missing["code"] != float64(http.StatusNotFound) {
				t.Fatalf("deleted task details = %v", missing)
			}
		}
	}
}

func TestAbortRequiresMatchingExecutionWhenTaskIDProvided(t *testing.T) {
	f := newJobFixture(t)
	headers := cookieHeader(f.login(t))
	_, created := f.call(t, http.MethodPost, "/svr/job", map[string]any{
		"srcPath": "/source/", "dstPath": "/target/", "openlistId": 1, "isCron": 2, "enable": 1,
	}, headers)
	jobID := int64(created["data"].(map[string]any)["id"].(float64))
	old, err := f.store.InsertTask(jobID, 100, repository.TaskStatusSuccess, 0)
	if err != nil {
		t.Fatal(err)
	}
	next, err := f.store.InsertTask(jobID, 101, repository.TaskStatusRunning, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	f.registry.TrackRun(jobID, next, cancel)
	defer f.registry.FinishRun(jobID)
	abort := func(taskID int64) map[string]any {
		_, reply := f.call(t, http.MethodPut, "/svr/job", map[string]any{"id": jobID, "taskId": taskID, "pause": true, "abort": true}, headers)
		return reply
	}
	if reply := abort(old); reply["code"] != float64(500) || ctx.Err() != nil {
		t.Fatalf("stale abort affected the next run: %v, %v", reply, ctx.Err())
	}
	if reply := abort(next); reply["code"] != float64(200) || context.Cause(ctx) != scheduler.ErrAbortedByOperator {
		t.Fatalf("matching abort was ignored: %v, %v", reply, context.Cause(ctx))
	}
}

func TestDeletingRetryHistoryPreservesOriginalFileOutcome(t *testing.T) {
	f := newJobFixture(t)
	headers := cookieHeader(f.login(t))
	source, err := f.store.InsertTask(1, 100, repository.TaskStatusPartial, 0)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := f.store.InsertTask(1, 101, repository.TaskStatusRunning, 1)
	if err != nil {
		t.Fatal(err)
	}
	itemID, err := f.store.Insert("insert into job_task_item(taskId,fileName,status,retryTaskId,lastRetryStatus,isPath,type) values(?,'succeeded',7,?,2,0,0)", source, retry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Exec("insert into job_task_item(taskId,fileName,status,retryTaskId,isPath,type) values(?,'unfinished',7,?,0,0)", source, retry); err != nil {
		t.Fatal(err)
	}
	assertCanDelete := func(want bool) {
		t.Helper()
		_, reply := f.call(t, http.MethodGet, "/svr/job?id=1&pageNum=1&pageSize=10", nil, headers)
		for _, item := range reply["data"].(map[string]any)["dataList"].([]any) {
			row := item.(map[string]any)
			if row["id"] == float64(source) {
				if row["canDelete"] != want {
					t.Fatalf("source canDelete = %v, want %v", row["canDelete"], want)
				}
				return
			}
		}
		t.Fatal("source task missing from history")
	}
	assertCanDelete(false)
	_, blocked := f.call(t, http.MethodDelete, "/svr/job", map[string]any{"taskId": source}, headers)
	if blocked["code"] != float64(500) {
		t.Fatalf("source deletion should be blocked by the active retry: %v", blocked)
	}
	if err := f.store.SetTaskStatus(retry, repository.TaskStatusPartial, stringPtr("remote offline"), nil); err != nil {
		t.Fatal(err)
	}
	assertCanDelete(true)
	_, deleted := f.call(t, http.MethodDelete, "/svr/job", map[string]any{"taskId": retry}, headers)
	if deleted["code"] != float64(200) {
		t.Fatalf("delete retry history = %v", deleted)
	}
	_, reply := f.call(t, http.MethodGet, "/svr/job?files=true&taskId="+itoaFast(float64(source)), nil, headers)
	rows := reply["data"].(map[string]any)["dataList"].([]any)
	if len(rows) != 2 {
		t.Fatalf("original files = %v", rows)
	}
	succeeded := rows[0].(map[string]any)["retry"].(map[string]any)
	unfinished := rows[1].(map[string]any)["retry"].(map[string]any)
	if succeeded["status"] != float64(2) || succeeded["id"] != nil || unfinished["status"] != float64(3) || unfinished["errMsg"] != "remote offline" {
		t.Fatalf("retry outcomes after deletion = %v, %v", succeeded, unfinished)
	}
	if _, _, err := f.store.ClaimFileRetries(source, 1, &itemID, nil); err != repository.ErrFileRetryAlreadyRetried {
		t.Fatalf("successful file became eligible for retry: %v", err)
	}
}

// TestRetryActionsAreExplicit covers retryAll / retryFile.
func TestRetryActionsAreExplicit(t *testing.T) {
	f := newJobFixture(t)
	cookie := f.login(t)
	_, created := f.call(t, http.MethodPost, "/svr/job", map[string]any{
		"srcPath": "/r/", "dstPath": "/rr/", "openlistId": 1, "method": 1,
		"interval": 30, "isCron": 0, "enable": 1, "sourceMode": 0,
	}, cookieHeader(cookie))
	jobID := int64(created["data"].(map[string]any)["id"].(float64))
	taskID, err := f.store.InsertTask(jobID, 1700000000, repository.TaskStatusRunning, 0)
	if err != nil {
		t.Fatalf("insert task: %v", err)
	}
	if _, err := f.store.Exec("insert into job_task_item(taskId, srcPath, dstPath, isPath, fileName, fileSize, type, status) "+
		"values (?, '/a', '/b', 0, 'a', 10, 0, 7)", taskID); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	if err := f.store.SetTaskStatus(taskID, repository.TaskStatusPartial, nil, nil); err != nil {
		t.Fatalf("set status: %v", err)
	}

	// Nothing eligible in a successful task.
	_, envelope := f.call(t, http.MethodPut, "/svr/job", map[string]any{"action": "retryAll", "taskId": 999},
		cookieHeader(cookie))
	if envelope["code"] != float64(500) {
		t.Fatalf("retry of an unknown task = %v", envelope)
	}

	// A retry claims the item and returns its task id before the transfer finishes.
	_, envelope = f.call(t, http.MethodPut, "/svr/job", map[string]any{"action": "retryFile", "taskId": taskID, "itemId": 1}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("retryFile = %v", envelope)
	}
	data := envelope["data"].(map[string]any)
	if data["count"] != float64(1) {
		t.Fatalf("retry count = %v", data)
	}
	retryID := int64(data["id"].(float64))
	deadline := time.Now().Add(5 * time.Second)
	for {
		task, err := f.store.TaskByID(retryID)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status > repository.TaskStatusRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retry did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestGroupAndLinkEndpoints covers the group and link controllers.
func TestGroupAndLinkEndpoints(t *testing.T) {
	f := newJobFixture(t)
	cookie := f.login(t)

	_, envelope := f.call(t, http.MethodPost, "/svr/job/groups", map[string]any{"name": "G1"}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("create group = %v", envelope)
	}
	groupID := envelope["data"].(map[string]any)["id"].(float64)

	_, envelope = f.call(t, http.MethodGet, "/svr/job/groups?includeJobs=1", nil, cookieHeader(cookie))
	payload, _ := envelope["data"].(map[string]any)
	if _, ok := payload["jobs"]; !ok {
		t.Fatalf("includeJobs was ignored: %v", payload)
	}

	_, envelope = f.call(t, http.MethodPut, "/svr/job/groups", map[string]any{"id": groupID, "name": "G2"}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("rename = %v", envelope)
	}
	_, envelope = f.call(t, http.MethodPut, "/svr/job/groups", map[string]any{"action": "nope"}, cookieHeader(cookie))
	if envelope["code"] != float64(500) {
		t.Fatalf("unknown group action = %v", envelope)
	}

	// Links need two jobs.
	ids := make([]float64, 0, 2)
	for i, path := range []string{"/l1/", "/l2/"} {
		_, created := f.call(t, http.MethodPost, "/svr/job", map[string]any{
			"srcPath": path, "dstPath": "/linkdst" + itoaFast(float64(i)) + "/", "openlistId": 1, "method": 1,
			"interval": 30, "isCron": 0, "enable": 1, "sourceMode": 0,
		}, cookieHeader(cookie))
		if created["code"] != float64(200) {
			t.Fatalf("create job %d = %v", i, created)
		}
		ids = append(ids, created["data"].(map[string]any)["id"].(float64))
	}
	_, envelope = f.call(t, http.MethodPost, "/svr/job/links", map[string]any{
		"source": ids[0], "targets": []any{ids[1]}, "condition": "success", "minutes": 5,
	}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("create link = %v", envelope)
	}
	linkID := envelope["data"].(float64)

	_, envelope = f.call(t, http.MethodGet, "/svr/job/links", nil, cookieHeader(cookie))
	overview, _ := envelope["data"].(map[string]any)
	if rules, _ := overview["rules"].([]any); len(rules) != 1 {
		t.Fatalf("link overview = %v", overview)
	}

	_, envelope = f.call(t, http.MethodGet, "/svr/job/links?id="+itoaFast(linkID), nil, cookieHeader(cookie))
	history, _ := envelope["data"].(map[string]any)
	if _, ok := history["count"]; !ok {
		t.Fatalf("link history = %v", history)
	}

	_, envelope = f.call(t, http.MethodDelete, "/svr/job/links",
		map[string]any{"action": "remove", "id": linkID}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("remove link = %v", envelope)
	}
	_, envelope = f.call(t, http.MethodDelete, "/svr/job/links", map[string]any{"action": "bad"}, cookieHeader(cookie))
	if envelope["code"] != float64(500) {
		t.Fatalf("unknown link action = %v", envelope)
	}
}

// TestJobDeleteRemovesTasks covers DELETE /svr/job.
func TestJobDeleteRemovesTasks(t *testing.T) {
	f := newJobFixture(t)
	cookie := f.login(t)
	_, created := f.call(t, http.MethodPost, "/svr/job", map[string]any{
		"srcPath": "/del/", "dstPath": "/del2/", "openlistId": 1, "method": 1,
		"interval": 30, "isCron": 0, "enable": 1, "sourceMode": 0,
	}, cookieHeader(cookie))
	jobID := int64(created["data"].(map[string]any)["id"].(float64))
	taskID, err := f.store.InsertTask(jobID, 1700000000, repository.TaskStatusSuccess, 0)
	if err != nil {
		t.Fatalf("insert task: %v", err)
	}

	_, envelope := f.call(t, http.MethodDelete, "/svr/job", map[string]any{"id": jobID}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("delete job = %v", envelope)
	}
	var tasks int
	if err := f.store.DB().QueryRow("select count(*) from job_task where id=?", taskID).Scan(&tasks); err != nil {
		t.Fatalf("count tasks: %v", err)
	} else if tasks != 0 {
		t.Fatalf("deleting a job left %d tasks", tasks)
	}

	// A duplicate job is rejected with the frozen same_exists message.
	for i := 0; i < 2; i++ {
		_, envelope = f.call(t, http.MethodPost, "/svr/job", map[string]any{
			"srcPath": "/dup/", "dstPath": "/dup2/", "openlistId": 1, "method": 1,
			"interval": 30, "isCron": 0, "enable": 1, "sourceMode": 0,
		}, cookieHeader(cookie))
	}
	if envelope["code"] != float64(500) {
		t.Fatalf("duplicate job = %v", envelope)
	}
}

// TestJobValidationErrors covers the frozen validation messages.
func TestJobValidationErrors(t *testing.T) {
	f := newJobFixture(t)
	cookie := f.login(t)
	cases := []map[string]any{
		// Overlapping source and target.
		{"srcPath": "/same/", "dstPath": "/same/", "openlistId": 1, "method": 1, "interval": 30, "isCron": 0, "sourceMode": 0},
		// Invalid file size range.
		{"srcPath": "/a/", "dstPath": "/b/", "openlistId": 1, "method": 1, "interval": 30, "isCron": 0,
			"minFileSize": 10, "maxFileSize": 5, "sourceMode": 0},
		// Invalid filter value.
		{"srcPath": "/c/", "dstPath": "/d/", "openlistId": 1, "method": 1, "interval": 30, "isCron": 0,
			"minFileSize": -1, "sourceMode": 0},
	}
	for _, body := range cases {
		_, envelope := f.call(t, http.MethodPost, "/svr/job", body, cookieHeader(cookie))
		if envelope["code"] != float64(500) {
			t.Errorf("invalid job %v was accepted: %v", body, envelope)
			continue
		}
		if msg, _ := envelope["msg"].(string); msg == "" {
			t.Errorf("invalid job %v produced no message", body)
		}
	}
}

func itoaFast(value float64) string {
	out, err := json.Marshal(int64(value))
	if err != nil {
		return "0"
	}
	return string(out)
}
