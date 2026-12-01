package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// opsCall is one request the driver made to the synthetic Alipan API.
type opsCall struct {
	Endpoint string
	Body     map[string]any
}

// opsPeer stands in for openapi.alipan.com: it records every call and lets a test
// drive the listing and the failure status of each endpoint.
type opsPeer struct {
	mutex   sync.Mutex
	calls   []opsCall
	list    func(call int, body map[string]any) ([]map[string]any, string)
	respond func(endpoint string) (int, string)
}

func (p *opsPeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	p.mutex.Lock()
	p.calls = append(p.calls, opsCall{Endpoint: r.URL.Path, Body: body})
	count := len(p.calls)
	p.mutex.Unlock()

	if r.URL.Path == "/adrive/v1.0/openFile/list" && p.list != nil {
		items, next := p.list(count, body)
		payload := map[string]any{"items": items}
		if next != "" {
			payload["next_marker"] = next
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
		return
	}
	if p.respond != nil {
		if status, raw := p.respond(r.URL.Path); status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(raw))
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("{}"))
}

func (p *opsPeer) callsTo(endpoint string) []opsCall {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	out := make([]opsCall, 0, len(p.calls))
	for _, call := range p.calls {
		if call.Endpoint == endpoint {
			out = append(out, call)
		}
	}
	return out
}

func (p *opsPeer) total() int {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	return len(p.calls)
}

// opsDriver builds a driver pinned to the peer with a drive id, so no
// getDriveInfo call is needed.
func opsDriver(t *testing.T, peer *opsPeer) *AliyunDriver {
	t.Helper()
	server := httptest.NewServer(peer)
	t.Cleanup(server.Close)
	driver, err := NewAliyunDriver(Config{
		"access_token": "token", "drive_id": "d1", "api_url": server.URL,
	}, nil)
	if err != nil {
		t.Fatalf("new driver: %v", err)
	}
	return driver
}

func TestAliyunCopyAcrossMountsInOneDrive(t *testing.T) {
	peer := &opsPeer{list: func(_ int, body map[string]any) ([]map[string]any, string) {
		if body["parent_file_id"] == "root" {
			return []map[string]any{entry("src-id", "sample", "file", 5)}, ""
		}
		return nil, ""
	}, respond: func(endpoint string) (int, string) {
		if strings.HasSuffix(endpoint, "/copy") {
			return 200, `{"file_id":"copy-id"}`
		}
		return 0, ""
	}}
	src := opsDriver(t, peer)
	dst, err := NewAliyunDriver(Config{"access_token": "second", "api_url": src.apiURL, "drive_id": "d1", "root_folder_id": "other-root"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Copy(context.Background(), src, "/sample", dst, "/sample", nil, nil); err != nil {
		t.Fatal(err)
	}
	calls := peer.callsTo("/adrive/v1.0/openFile/copy")
	if len(calls) != 1 || calls[0].Body["to_parent_file_id"] != "other-root" || calls[0].Body["file_id"] != "src-id" || calls[0].Body["auto_rename"] != false {
		t.Fatalf("unexpected cloud copy: %v", calls)
	}
}

// entry is one synthetic Alipan listing row.
func entry(id, name, kind string, size int64) map[string]any {
	row := map[string]any{"file_id": id, "name": name, "type": kind}
	if kind == "file" {
		row["size"] = size
	}
	return row
}

// TestAliyunListReadsEveryMarkerPage proves the marker walk finishes a listing:
// three pages, the last one short, with no duplicate and no missing entry.
func TestAliyunListReadsEveryMarkerPage(t *testing.T) {
	pages := [][]map[string]any{
		{entry("f1", "a.txt", "file", 1), entry("f2", "b.txt", "file", 2)},
		{entry("d1", "docs", "folder", 0), entry("f3", "c.txt", "file", 3)},
		{entry("f4", "d.txt", "file", 4)},
	}
	peer := &opsPeer{list: func(call int, body map[string]any) ([]map[string]any, string) {
		index := call - 1
		if index >= len(pages) {
			return nil, ""
		}
		next := ""
		if index+1 < len(pages) {
			next = fmt.Sprintf("marker-%d", index+1)
		}
		return pages[index], next
	}}
	driver := opsDriver(t, peer)

	entries, err := driver.List(context.Background(), "/", false)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("entries = %d, want 5: %+v", len(entries), entries)
	}
	// The driver orders folders first, then by name; the point here is that every
	// page arrived, so assert the set plus each entry's shape.
	byName := map[string]Entry{}
	for _, item := range entries {
		if _, seen := byName[item.Name]; seen {
			t.Fatalf("duplicate %q", item.Name)
		}
		byName[item.Name] = item
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt", "docs"} {
		if _, present := byName[name]; !present {
			t.Fatalf("missing %q from %v", name, byName)
		}
	}
	if !byName["docs"].IsDir || byName["docs"].Size != nil {
		t.Fatalf("folder entry = %+v, want IsDir and no size", byName["docs"])
	}
	if byName["c.txt"].IsDir || byName["c.txt"].SizeOrZero() != 3 {
		t.Fatalf("file entry = %+v", byName["c.txt"])
	}
	if !entries[0].IsDir {
		t.Fatalf("entries[0] = %+v, want the folder first", entries[0])
	}

	calls := peer.callsTo("/adrive/v1.0/openFile/list")
	if len(calls) != 3 {
		t.Fatalf("list calls = %d, want 3", len(calls))
	}
	for index, call := range calls {
		if call.Body["drive_id"] != "d1" || call.Body["parent_file_id"] != "root" {
			t.Errorf("call %d body = %v", index, call.Body)
		}
		if call.Body["order_by"] != "name" || call.Body["order_direction"] != "ASC" {
			t.Errorf("call %d order = %v", index, call.Body)
		}
		if limit, _ := call.Body["limit"].(float64); int64(limit) != aliyunListLimit {
			t.Errorf("call %d limit = %v, want %d", index, call.Body["limit"], aliyunListLimit)
		}
		switch index {
		case 0:
			if _, present := call.Body["marker"]; present {
				t.Errorf("first page must not send a marker: %v", call.Body)
			}
		default:
			if want := fmt.Sprintf("marker-%d", index); call.Body["marker"] != want {
				t.Errorf("call %d marker = %v, want %q", index, call.Body["marker"], want)
			}
		}
	}
}

// TestAliyunListCoversEmptyAndHomogeneousDirectories covers the shapes a sync
// meets most often, including a directory that only holds folders.
func TestAliyunListCoversEmptyAndHomogeneousDirectories(t *testing.T) {
	cases := []struct {
		name    string
		items   []map[string]any
		wantLen int
	}{
		{"empty", nil, 0},
		{"only directories", []map[string]any{
			entry("d1", "a", "folder", 0), entry("d2", "b", "folder", 0),
		}, 2},
		{"only files", []map[string]any{
			entry("f1", "a", "file", 7), entry("f2", "b", "file", 8), entry("f3", "c", "file", 9),
		}, 3},
		{"mixed", []map[string]any{
			entry("f1", "a", "file", 1), entry("d1", "b", "folder", 0), entry("f2", "c", "file", 2),
		}, 3},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			peer := &opsPeer{list: func(int, map[string]any) ([]map[string]any, string) {
				return testCase.items, ""
			}}
			driver := opsDriver(t, peer)
			entries, err := driver.List(context.Background(), "/", false)
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			if len(entries) != testCase.wantLen {
				t.Fatalf("entries = %d, want %d", len(entries), testCase.wantLen)
			}
			for _, item := range testCase.items {
				found := false
				for _, got := range entries {
					if got.Name == item["name"] {
						found = true
						if wantDir := item["type"] == "folder"; got.IsDir != wantDir {
							t.Errorf("%v IsDir = %v, want %v", item["name"], got.IsDir, wantDir)
						}
					}
				}
				if !found {
					t.Errorf("missing %v", item["name"])
				}
			}
			// One page with no marker is a complete listing: exactly one request.
			if calls := peer.callsTo("/adrive/v1.0/openFile/list"); len(calls) != 1 {
				t.Fatalf("list calls = %d, want 1", len(calls))
			}
		})
	}
}

// TestAliyunListRefusesAStuckMarker pins the guard against a server that repeats
// the same marker: paging must stop, not spin.
func TestAliyunListRefusesAStuckMarker(t *testing.T) {
	peer := &opsPeer{list: func(call int, body map[string]any) ([]map[string]any, string) {
		if call > 5 {
			return nil, ""
		}
		return []map[string]any{entry("f1", "a", "file", 1)}, "stuck"
	}}
	driver := opsDriver(t, peer)
	_, err := driver.List(context.Background(), "/", false)
	if err == nil {
		t.Fatal("a marker that never advances must be refused")
	}
	if calls := peer.callsTo("/adrive/v1.0/openFile/list"); len(calls) > 3 {
		t.Fatalf("list calls = %d, want the walk to stop immediately", len(calls))
	}
	var apiError *AliyunAPIError
	if errors.As(err, &apiError) {
		t.Fatalf("the guard must report its own error, got %v", err)
	}
}

// tinyTree serves a two-level tree so resolve, Move and Rename can run.
func tinyTree() func(call int, body map[string]any) ([]map[string]any, string) {
	return func(call int, body map[string]any) ([]map[string]any, string) {
		if body["parent_file_id"] == "fdocs" {
			return nil, ""
		}
		return []map[string]any{
			entry("f1", "a.txt", "file", 5),
			entry("fdocs", "docs", "folder", 0),
		}, ""
	}
}

// TestAliyunMoveAndRenameRequestShapes pins the frozen request bodies.
func TestAliyunMoveAndRenameRequestShapes(t *testing.T) {
	peer := &opsPeer{list: tinyTree()}
	driver := opsDriver(t, peer)
	ctx := context.Background()

	if err := driver.Rename(ctx, "/a.txt", "b.txt"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	updates := peer.callsTo("/adrive/v1.0/openFile/update")
	if len(updates) != 1 {
		t.Fatalf("update calls = %d, want 1", len(updates))
	}
	body := updates[0].Body
	if body["drive_id"] != "d1" || body["file_id"] != "f1" || body["name"] != "b.txt" {
		t.Fatalf("rename body = %v", body)
	}
	if body["check_name_mode"] != "refuse" {
		t.Errorf("rename check_name_mode = %v, want refuse (a rename must not duplicate)", body["check_name_mode"])
	}

	if err := driver.Move(ctx, "/a.txt", "/docs/a.txt", nil, nil); err != nil {
		t.Fatalf("move: %v", err)
	}
	moves := peer.callsTo("/adrive/v1.0/openFile/move")
	if len(moves) != 1 {
		t.Fatalf("move calls = %d, want 1", len(moves))
	}
	moved := moves[0].Body
	if moved["drive_id"] != "d1" || moved["file_id"] != "f1" || moved["to_parent_file_id"] != "fdocs" {
		t.Fatalf("move body = %v", moved)
	}
	// Frozen sends the target name in the same request and refuses a collision.
	if moved["new_name"] != "a.txt" {
		t.Errorf("move new_name = %v, want a.txt", moved["new_name"])
	}
	if moved["check_name_mode"] != "refuse" {
		t.Errorf("move check_name_mode = %v, want refuse", moved["check_name_mode"])
	}
	if updates := peer.callsTo("/adrive/v1.0/openFile/update"); len(updates) != 1 {
		t.Errorf("move must not follow up with an update; update calls = %d", len(updates))
	}
}

// TestAliyunMoveSendsOneRequest covers the three shapes a cloud move can take.
func TestAliyunMoveSendsOneRequest(t *testing.T) {
	t.Run("cross directory rename is one move with new_name", func(t *testing.T) {
		peer := &opsPeer{list: tinyTree()}
		driver := opsDriver(t, peer)
		if err := driver.Move(context.Background(), "/a.txt", "/docs/b.txt", nil, nil); err != nil {
			t.Fatalf("move: %v", err)
		}
		if updates := peer.callsTo("/adrive/v1.0/openFile/update"); len(updates) != 0 {
			t.Fatalf("a cross-directory move must not send update: %+v", updates)
		}
		moves := peer.callsTo("/adrive/v1.0/openFile/move")
		if len(moves) != 1 {
			t.Fatalf("move calls = %d, want 1", len(moves))
		}
		if moves[0].Body["new_name"] != "b.txt" || moves[0].Body["check_name_mode"] != "refuse" {
			t.Fatalf("move body = %v", moves[0].Body)
		}
	})

	t.Run("same directory rename is one update", func(t *testing.T) {
		peer := &opsPeer{list: tinyTree()}
		driver := opsDriver(t, peer)
		if err := driver.Move(context.Background(), "/a.txt", "/b.txt", nil, nil); err != nil {
			t.Fatalf("move: %v", err)
		}
		if moves := peer.callsTo("/adrive/v1.0/openFile/move"); len(moves) != 0 {
			t.Fatalf("an in-place rename must not move: %+v", moves)
		}
		updates := peer.callsTo("/adrive/v1.0/openFile/update")
		if len(updates) != 1 {
			t.Fatalf("update calls = %d, want 1", len(updates))
		}
		if updates[0].Body["name"] != "b.txt" || updates[0].Body["check_name_mode"] != "refuse" {
			t.Fatalf("update body = %v", updates[0].Body)
		}
		if _, present := updates[0].Body["new_name"]; present {
			t.Fatalf("an in-place rename must not send new_name: %v", updates[0].Body)
		}
	})

	t.Run("moving onto itself writes nothing", func(t *testing.T) {
		peer := &opsPeer{list: tinyTree()}
		driver := opsDriver(t, peer)
		if err := driver.Move(context.Background(), "/a.txt", "/a.txt", nil, nil); err != nil {
			t.Fatalf("move: %v", err)
		}
		if moves := peer.callsTo("/adrive/v1.0/openFile/move"); len(moves) != 0 {
			t.Fatalf("move calls = %d, want 0", len(moves))
		}
		if updates := peer.callsTo("/adrive/v1.0/openFile/update"); len(updates) != 0 {
			t.Fatalf("update calls = %d, want 0", len(updates))
		}
	})
}

// TestAliyunMoveRefusesAnExistingTarget proves a collision is reported, never
// silently overwritten: the caller keeps the status and the cloud error code.
func TestAliyunMoveRefusesAnExistingTarget(t *testing.T) {
	peer := &opsPeer{
		list: tinyTree(),
		respond: func(endpoint string) (int, string) {
			if endpoint == "/adrive/v1.0/openFile/move" {
				return http.StatusConflict, "{\"code\":\"Conflict\",\"message\":\"name exists\"}"
			}
			return 0, ""
		},
	}
	driver := opsDriver(t, peer)
	err := driver.Move(context.Background(), "/a.txt", "/docs/a.txt", nil, nil)
	var apiError *AliyunAPIError
	if !errors.As(err, &apiError) {
		t.Fatalf("error = %v, want AliyunAPIError", err)
	}
	if apiError.Status != http.StatusConflict || apiError.Code != "Conflict" {
		t.Fatalf("error = %+v, want 409/Conflict", apiError)
	}
	if !strings.Contains(apiError.Error(), "name exists") {
		t.Fatalf("error message = %q", apiError.Error())
	}
	// Nothing is retried behind the caller's back: one move, no update fallback.
	if moves := peer.callsTo("/adrive/v1.0/openFile/move"); len(moves) != 1 {
		t.Fatalf("move calls = %d, want 1", len(moves))
	}
	if updates := peer.callsTo("/adrive/v1.0/openFile/update"); len(updates) != 0 {
		t.Fatalf("update calls = %d, want 0", len(updates))
	}
}

// TestAliyunErrorsSurfaceAsAPIErrors covers the three status codes a cloud file
// operation can meet.
func TestAliyunErrorsSurfaceAsAPIErrors(t *testing.T) {
	cases := []struct {
		status int
		code   string
	}{
		{http.StatusForbidden, "Forbidden"},
		{http.StatusNotFound, "NotFound"},
		{http.StatusConflict, "Conflict"},
	}
	for _, testCase := range cases {
		t.Run(testCase.code, func(t *testing.T) {
			peer := &opsPeer{
				list: tinyTree(),
				respond: func(endpoint string) (int, string) {
					if endpoint == "/adrive/v1.0/openFile/update" {
						return testCase.status, fmt.Sprintf("{\"code\":%q,\"message\":\"nope\"}", testCase.code)
					}
					return 0, ""
				},
			}
			driver := opsDriver(t, peer)
			err := driver.Rename(context.Background(), "/a.txt", "b.txt")
			var apiError *AliyunAPIError
			if !errors.As(err, &apiError) {
				t.Fatalf("error = %v, want AliyunAPIError", err)
			}
			if apiError.Status != testCase.status || apiError.Code != testCase.code {
				t.Fatalf("error = %+v, want status %d code %q", apiError, testCase.status, testCase.code)
			}
			if apiError.Error() == "" {
				t.Fatal("the error must carry a message")
			}
		})
	}
}
