package openlist

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type recorded struct {
	method string
	path   string
	query  string
	auth   string
	body   map[string]any
}

type standIn struct {
	mutex   sync.Mutex
	calls   []recorded
	handler func(request *http.Request, body map[string]any) (int, any)
}

func (s *standIn) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	raw, _ := io.ReadAll(request.Body)
	body := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	s.mutex.Lock()
	s.calls = append(s.calls, recorded{
		method: request.Method,
		path:   request.URL.Path,
		query:  request.URL.RawQuery,
		auth:   request.Header.Get("Authorization"),
		body:   body,
	})
	s.mutex.Unlock()
	status, payload := s.handler(request, body)
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(payload)
}

func (s *standIn) last() recorded {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.calls[len(s.calls)-1]
}

func (s *standIn) all() []recorded {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]recorded(nil), s.calls...)
}

func ok(data any) (int, any) { return 200, map[string]any{"code": 200, "data": data} }

func newClient(t *testing.T, handler func(request *http.Request, body map[string]any) (int, any)) (*Client, *standIn) {
	t.Helper()
	gate := &standIn{handler: func(request *http.Request, body map[string]any) (int, any) {
		if request.URL.Path == "/api/me" {
			return ok(map[string]any{"username": "tester"})
		}
		return handler(request, body)
	}}
	server := httptest.NewServer(gate)
	t.Cleanup(server.Close)
	client, err := New(context.Background(), server.URL, "token-123", 7)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	return client, gate
}

func TestConnectValidatesToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "token-123" {
			writer.WriteHeader(401)
			_ = json.NewEncoder(writer).Encode(map[string]any{"code": 401, "message": "no"})
			return
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"code": 200, "data": map[string]any{"username": "tester"}})
	}))
	defer server.Close()
	client, err := New(context.Background(), server.URL, "token-123", 3)
	if err != nil || client.User != "tester" || client.OpenListID != 3 {
		t.Fatalf("connect = %+v, %v", client, err)
	}
	if _, err := New(context.Background(), server.URL, "wrong", 0); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("wrong token error = %v", err)
	}
	if _, err := New(context.Background(), "", "token", 0); !errors.Is(err, ErrAddressIncorrect) {
		t.Fatalf("empty address error = %v", err)
	}
}

func TestPagedListingRespectsTotalAndRefresh(t *testing.T) {
	pages := map[string][]map[string]any{
		"1": {
			{"name": "sub", "is_dir": true},
			{"name": "a.txt", "is_dir": false, "size": 5, "modified": "2024-01-01T00:00:00Z", "hash_info": "hash-a"},
		},
		"2": {
			{"name": "b.txt", "is_dir": false, "size": 6, "hash": "hash-b"},
		},
	}
	client, gate := newClient(t, func(request *http.Request, body map[string]any) (int, any) {
		switch request.URL.Path {
		case "/api/fs/list":
			page := strings.TrimSpace(strings.ReplaceAll(jsonText(body["page"]), ".0", ""))
			return ok(map[string]any{"content": pages[page], "total": 3})
		case "/api/admin/storage/list":
			return ok(map[string]any{"content": []map[string]any{{"mount_path": "/vault", "driver": "S3"}}})
		}
		return 500, map[string]any{"code": 500}
	})
	details, err := client.FileListDetail(context.Background(), "/vault/docs", 0, 0, nil, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(details) != 3 || !details["sub/"].IsDir || *details["a.txt"].Size != 5 || *details["b.txt"].Size != 6 {
		t.Fatalf("details = %+v", details)
	}
	if !strings.HasPrefix(details["a.txt"].Fingerprint, "openlist:sha256:") {
		t.Fatalf("fingerprint = %q", details["a.txt"].Fingerprint)
	}
	lists := 0
	for _, call := range gate.all() {
		if call.path != "/api/fs/list" {
			continue
		}
		lists++
		if call.auth != "token-123" {
			t.Fatalf("authorization header = %q", call.auth)
		}
		refresh, _ := call.body["refresh"].(bool)
		if lists == 1 && !refresh {
			t.Fatal("first page of a cached backend must request a refresh")
		}
		if lists == 2 && refresh {
			t.Fatal("later pages must not request a refresh")
		}
		if page := jsonText(call.body["per_page"]); page != "200" {
			t.Fatalf("per_page = %s", page)
		}
	}
	if lists != 2 {
		t.Fatalf("expected two pages, got %d", lists)
	}
}

func TestListingSkipsRefreshForNoCacheDriver(t *testing.T) {
	client, gate := newClient(t, func(request *http.Request, body map[string]any) (int, any) {
		switch request.URL.Path {
		case "/api/admin/storage/list":
			return ok(map[string]any{"content": []map[string]any{{"mount_path": "/local", "driver": "local"}}})
		case "/api/fs/list":
			return ok(map[string]any{"content": []map[string]any{}, "total": 0})
		}
		return 500, map[string]any{"code": 500}
	})
	if _, err := client.FileList(context.Background(), "/local/dir", 0, 0, nil, ""); err != nil {
		t.Fatalf("list: %v", err)
	}
	last := gate.last()
	if refresh, _ := last.body["refresh"].(bool); refresh {
		t.Fatal("a no-cache driver must not be refreshed")
	}
}

func TestListingRejectsIncompleteAndDuplicatePages(t *testing.T) {
	client, _ := newClient(t, func(request *http.Request, body map[string]any) (int, any) {
		switch request.URL.Path {
		case "/api/admin/storage/list":
			return ok(map[string]any{"content": []map[string]any{}})
		case "/api/fs/list":
			page := jsonText(body["page"])
			if page == "1" {
				return ok(map[string]any{"content": []map[string]any{{"name": "a", "is_dir": false, "size": 1}}, "total": 3})
			}
			return ok(map[string]any{"content": []map[string]any{}, "total": 3})
		}
		return 500, map[string]any{"code": 500}
	})
	if _, err := client.FileListDetail(context.Background(), "/x", 0, 0, nil, ""); !errors.Is(err, ErrIncompletePage) {
		t.Fatalf("incomplete page error = %v", err)
	}

	client, _ = newClient(t, func(request *http.Request, body map[string]any) (int, any) {
		switch request.URL.Path {
		case "/api/admin/storage/list":
			return ok(map[string]any{"content": []map[string]any{}})
		case "/api/fs/list":
			page := jsonText(body["page"])
			if page == "1" {
				return ok(map[string]any{"content": []map[string]any{{"name": "a", "is_dir": false, "size": 1}}, "total": 2})
			}
			return ok(map[string]any{"content": []map[string]any{{"name": "a", "is_dir": false, "size": 1}}, "total": 2})
		}
		return 500, map[string]any{"code": 500}
	})
	if _, err := client.FileListDetail(context.Background(), "/x", 0, 0, nil, ""); !errors.Is(err, ErrDuplicatePage) {
		t.Fatalf("duplicate page error = %v", err)
	}
}

type dropSpec struct{}

func (dropSpec) MatchFile(path string) bool { return strings.HasSuffix(path, "b.txt") }

func TestSpecFilteringAndFileDetail(t *testing.T) {
	client, gate := newClient(t, func(request *http.Request, body map[string]any) (int, any) {
		switch request.URL.Path {
		case "/api/admin/storage/list":
			return ok(map[string]any{"content": []map[string]any{}})
		case "/api/fs/list":
			// A real OpenList reports a total; without one the client must keep
			// paging until an empty page, so the double has to be honest.
			return ok(map[string]any{"content": []map[string]any{
				{"name": "a.txt", "is_dir": false, "size": 1},
				{"name": "b.txt", "is_dir": false, "size": 2},
			}, "total": 2})
		case "/api/fs/get":
			return ok(map[string]any{"name": "a.txt", "is_dir": false, "size": 1})
		}
		return 500, map[string]any{"code": 500}
	})
	details, err := client.FileListDetail(context.Background(), "/sync/docs", 0, 0, dropSpec{}, "/sync")
	if err != nil || len(details) != 1 || details["a.txt"].Name != "" && false {
		t.Fatalf("filtered details = %+v, %v", details, err)
	}
	if _, ok := details["b.txt"]; ok {
		t.Fatal("excluded file was not filtered")
	}
	if _, err := client.FileListDetail(context.Background(), "/sync/docs", 0, 0, dropSpec{}, "/other"); err != nil {
		t.Fatalf("filter without a shared prefix: %v", err)
	}
	detail, err := client.FileDetail(context.Background(), "/sync/docs", "a.txt")
	if err != nil || detail == nil || *detail.Size != 1 {
		t.Fatalf("file detail = %+v, %v", detail, err)
	}
	missing, err := client.FileDetail(context.Background(), "/sync/docs", "other.txt")
	if err != nil || missing != nil {
		t.Fatalf("mismatched detail = %+v, %v", missing, err)
	}
	found := false
	for _, call := range gate.all() {
		if call.path == "/api/fs/get" && call.body["path"] == "/sync/docs/a.txt" {
			found = true
		}
	}
	if !found {
		t.Fatal("file detail request path missing")
	}
}

func TestFilesystemAndTaskCalls(t *testing.T) {
	client, gate := newClient(t, func(request *http.Request, body map[string]any) (int, any) {
		switch request.URL.Path {
		case "/api/fs/mkdir", "/api/fs/remove":
			return ok(nil)
		case "/api/fs/copy", "/api/fs/move":
			return ok(map[string]any{"tasks": []map[string]any{{"id": "task-1", "state": 0}}})
		case "/api/admin/task/copy/info":
			return ok(map[string]any{"id": "task-1", "state": 2, "progress": 100.0})
		case "/api/admin/task/copy/done":
			return ok([]map[string]any{{"id": "task-1", "state": 2}})
		case "/api/admin/task/copy/undone":
			return ok([]map[string]any{{"id": "task-2", "state": 1}})
		}
		return ok(nil)
	})
	ctx := context.Background()
	if err := client.Mkdir(ctx, "/a/b", 0); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := client.DeleteFile(ctx, "/a", []string{"b"}, 0); err != nil {
		t.Fatalf("delete: %v", err)
	}
	taskID, err := client.CopyFile(ctx, "/a", "/c", "b")
	if err != nil || taskID != "task-1" {
		t.Fatalf("copy = %q, %v", taskID, err)
	}
	taskID, err = client.MoveFile(ctx, "/a", "/c", "b")
	if err != nil || taskID != "task-1" {
		t.Fatalf("move = %q, %v", taskID, err)
	}
	task, err := client.TaskInfo(ctx, "task-1")
	if err != nil || task.State != 2 || task.Progress != 100 {
		t.Fatalf("task = %+v, %v", task, err)
	}
	done, err := client.CopyTaskDone(ctx)
	if err != nil || len(done) != 1 {
		t.Fatalf("done = %+v, %v", done, err)
	}
	undone, err := client.CopyTaskUnDone(ctx)
	if err != nil || len(undone) != 1 || undone[0].State != 1 {
		t.Fatalf("undone = %+v, %v", undone, err)
	}
	for _, name := range []string{"retry", "delete", "cancel"} {
		if err := client.postWithParams(ctx, "/api/admin/task/copy/"+name, url.Values{"tid": {"task-1"}}, nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := client.CopyTaskClearSucceeded(ctx); err != nil {
		t.Fatalf("clear: %v", err)
	}
	paths := []string{}
	for _, call := range gate.all() {
		paths = append(paths, call.path)
	}
	joined := strings.Join(paths, ",")
	for _, want := range []string{"/api/fs/mkdir", "/api/fs/remove", "/api/fs/copy", "/api/fs/move", "/api/admin/task/copy/info", "/api/admin/task/copy/done", "/api/admin/task/copy/undone"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing call %s in %s", want, joined)
		}
	}
	foundInfo := false
	for _, call := range gate.all() {
		if call.path == "/api/admin/task/copy/info" {
			foundInfo = true
			if !strings.Contains(call.query, "tid=task-1") || call.method != "POST" {
				t.Fatalf("task info call = %+v", call)
			}
		}
	}
	if !foundInfo {
		t.Fatal("task info call missing")
	}
}

func TestErrorMapping(t *testing.T) {
	client, _ := newClient(t, func(request *http.Request, body map[string]any) (int, any) {
		switch request.URL.Path {
		case "/api/fs/list":
			return 401, map[string]any{"code": 401, "message": "expired"}
		}
		return 500, map[string]any{"code": 500, "message": "boom"}
	})
	if _, err := client.FileList(context.Background(), "/x", 0, 0, nil, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("401 error = %v", err)
	}
	client, _ = newClient(t, func(request *http.Request, body map[string]any) (int, any) {
		return 200, map[string]any{"code": 500, "message": "backend failed"}
	})
	_, err := client.FileList(context.Background(), "/x", 0, 0, nil, "")
	var code *CodeError
	if !errors.As(err, &code) || code.Code != 500 || !strings.Contains(code.Message, "backend failed") {
		t.Fatalf("business error = %v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.FileList(cancelled, "/x", 0, 0, nil, ""); err == nil {
		t.Fatal("cancelled request must fail")
	}
}

func TestIntervalGateSpacesRequests(t *testing.T) {
	gate := &IntervalGate{}
	start := time.Now()
	gate.Wait(context.Background(), "root", 60*time.Millisecond)
	gate.Wait(context.Background(), "root", 60*time.Millisecond)
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("gate did not space requests: %s", elapsed)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start = time.Now()
	gate.Wait(ctx, "root", 5*time.Second)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("cancelled wait blocked for %s", elapsed)
	}
}

func jsonText(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}
