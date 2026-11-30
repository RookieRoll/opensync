package engines

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// cloudStore answers the engine row and the one Aliyun mount row.
type cloudStore struct {
	engine map[string]any
	mount  map[string]any
}

func (s cloudStore) QueryRows(query string, args ...any) ([]map[string]any, error) {
	switch {
	case strings.Contains(query, "from alist_list"):
		return []map[string]any{s.engine}, nil
	case strings.Contains(query, "from storage_mount"):
		return []map[string]any{s.mount}, nil
	}
	return nil, nil
}

func (s cloudStore) Exec(string, ...any) (int64, error)  { return 1, nil }
func (s cloudStore) Insert(string, ...any) (int64, error) { return 1, nil }

// cloudPeer is a paginated Alipan stand-in: root holds one folder, the folder
// holds two marker pages of files plus one directory.
type cloudPeer struct {
	mutex  sync.Mutex
	calls  []string
	called int
}

func (p *cloudPeer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	p.mutex.Lock()
	p.calls = append(p.calls, r.URL.Path)
	p.called++
	p.mutex.Unlock()
	w.Header().Set("Content-Type", "application/json")

	switch r.URL.Path {
	case "/adrive/v1.0/openFile/list":
		parent, _ := body["parent_file_id"].(string)
		if parent == "root" {
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
				{"file_id": "fphotos", "name": "photos", "type": "folder"},
			}})
			return
		}
		// fphotos: page 1 has two files and one folder, page 2 has one file.
		if marker, _ := body["marker"].(string); marker == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"file_id": "fa", "name": "a.txt", "type": "file", "size": 5},
					{"file_id": "fdocs", "name": "docs", "type": "folder"},
					{"file_id": "fb", "name": "b.txt", "type": "file", "size": 6},
				},
				"next_marker": "m2",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
			{"file_id": "fc", "name": "c.txt", "type": "file", "size": 7},
		}})
	default:
		_, _ = w.Write([]byte("{}"))
	}
}

func (p *cloudPeer) callsTo(suffix string) int {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	count := 0
	for _, call := range p.calls {
		if strings.HasSuffix(call, suffix) {
			count++
		}
	}
	return count
}

// TestCloudFileListReadsEveryPage is the HTTP-layer guard on the same rule the
// driver follows: a paginated cloud listing must be read to the end before the
// file manager shows it.
func TestCloudFileListReadsEveryPage(t *testing.T) {
	peer := &cloudPeer{}
	server := httptest.NewServer(peer)
	defer server.Close()

	config, _ := json.Marshal(map[string]any{
		"access_token": "token", "drive_id": "d1", "api_url": server.URL, "root_folder_id": "root",
	})
	service := New(cloudStore{
		engine: map[string]any{
			"id": int64(1), "remark": nil, "url": "taosync://internal", "userName": "TaoSync",
			"token": nil, "engineType": "taosync", "systemKey": "taosync",
			"protected": int64(1), "createTime": int64(0), "copyConcurrency": int64(5),
		},
		mount: map[string]any{
			"id": int64(1), "engineId": int64(1), "name": "photos", "driverType": "aliyun",
			"config": string(config), "enabled": int64(1), "configVersion": int64(1),
			"authVersion": int64(1), "copyConcurrency": int64(5), "cacheDays": int64(30),
			"cacheEpoch": int64(1), "createTime": int64(0),
		},
	}, "app-secret")

	entries, err := service.CloudFileOperation(context.Background(), map[string]any{
		"engineId": int64(1), "action": "fileList", "path": "/photos",
	})
	if err != nil {
		t.Fatalf("fileList: %v", err)
	}
	items, ok := entries.([]map[string]any)
	if !ok {
		t.Fatalf("fileList = %T", entries)
	}
	names := map[string]bool{}
	for _, item := range items {
		names[item["name"].(string)] = true
	}
	for _, want := range []string{"a.txt", "b.txt", "c.txt", "docs"} {
		if !names[want] {
			t.Fatalf("missing %q from %v", want, items)
		}
	}
	if len(items) != 4 {
		t.Fatalf("items = %d, want 4: %v", len(items), items)
	}
	// Three list calls: root, folder page 1, folder page 2.
	if got := peer.callsTo("/openFile/list"); got != 3 {
		t.Fatalf("list calls = %d, want 3 (root + two pages)", got)
	}
}

// TestCloudFileRenameAndTaskShape pins what the engine layer sends, and proves a
// task action never reaches the cloud: Aliyun has no async task endpoint, so
// fileTask/fileCancel stay on the engine task API.
func TestCloudFileRenameAndTaskShape(t *testing.T) {
	peer := &cloudPeer{}
	server := httptest.NewServer(peer)
	defer server.Close()
	config, _ := json.Marshal(map[string]any{
		"access_token": "token", "drive_id": "d1", "api_url": server.URL, "root_folder_id": "root",
	})
	service := New(cloudStore{
		engine: map[string]any{
			"id": int64(1), "remark": nil, "url": "taosync://internal", "userName": "TaoSync",
			"token": nil, "engineType": "taosync", "systemKey": "taosync",
			"protected": int64(1), "createTime": int64(0), "copyConcurrency": int64(5),
		},
		mount: map[string]any{
			"id": int64(1), "engineId": int64(1), "name": "photos", "driverType": "aliyun",
			"config": string(config), "enabled": int64(1), "configVersion": int64(1),
			"authVersion": int64(1), "copyConcurrency": int64(5), "cacheDays": int64(30),
			"cacheEpoch": int64(1), "createTime": int64(0),
		},
	}, "app-secret")

	renamed, err := service.CloudFileOperation(context.Background(), map[string]any{
		"engineId": int64(1), "action": "fileRename", "path": "/photos/a.txt", "name": "d.txt",
	})
	if err != nil {
		t.Fatalf("fileRename: %v", err)
	}
	result, _ := renamed.(map[string]any)
	if result["taskId"] != "rename:/photos/a.txt" {
		t.Fatalf("rename result = %v", result)
	}
	if got := peer.callsTo("/openFile/update"); got != 1 {
		t.Fatalf("update calls = %d, want 1", got)
	}

	before := peer.called
	if _, err := service.CloudFileOperation(context.Background(), map[string]any{
		"engineId": int64(1), "action": "fileTask", "taskId": "nope",
	}); err == nil {
		t.Fatal("an unknown engine task must be reported, not silently accepted")
	}
	if peer.called != before {
		t.Fatalf("fileTask reached the cloud %d times; Aliyun has no task endpoint", peer.called-before)
	}
}
