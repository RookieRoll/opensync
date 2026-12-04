package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

// TestOpenListMkdir covers controller/jobController.OpenList POST action=mkdir:
//
//	custom.createDirectory: an absolute parent, no creation at "/", a duplicate
//	name is refused, and a new name comes back as "path + '/'" after the engine
//	actually ran mkdir.
func TestOpenListMkdir(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	headers := cookieHeader(cookie)
	headers["Accept-Language"] = "en"
	peer, mkdirBody := openListDoubleCalls(t)

	_, envelope := f.call(t, http.MethodPost, "/svr/openlist", map[string]any{
		"url": peer.URL, "token": "t0ken", "remark": "peer",
	}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("seed engine: %v", envelope)
	}
	var openlistID float64
	rows, err := f.store.QueryRows("select id from openlist_list where remark='peer'")
	if err != nil || len(rows) != 1 {
		t.Fatalf("seeded engine: %v %v", rows, err)
	}
	openlistID = float64(rows[0]["id"].(int64))

	mkdir := func(parent, name any) map[string]any {
		_, body := f.call(t, http.MethodPost, "/svr/openlist", map[string]any{
			"action": "mkdir", "openlistId": openlistID, "parent": parent, "name": name,
		}, headers)
		return body
	}

	// 1. A relative parent is refused before anything reaches the engine.
	if body := mkdir("photos", "new"); body["msg"] != "an absolute parent path is required" {
		t.Errorf("relative parent: %v", body)
	}

	// 2. "/" is a forbidden parent, so the tree cannot grow a second root level.
	if body := mkdir("/", "new"); body["code"] != float64(500) || body["msg"] == "" {
		t.Errorf("root creation must be refused: %v", body)
	}

	// 3. An existing child name is refused. The engine lists bare names, so the
	//    comparison must be against the name, not against the resolved path.
	//
	//    FilePathList reports bare child names (/photos -> ["photos"]), so the
	//    guard has to compare the requested name, not the resolved child path.
	if body := mkdir("/photos", "photos"); body["code"] != float64(500) || body["msg"] == "" {
		t.Fatalf("duplicate name must be refused: %v", body)
	}
	if *mkdirBody != "" {
		t.Fatalf("a refused duplicate must not reach the engine: %q", *mkdirBody)
	}

	// 4. A fresh name is created through the engine and returned with a trailing
	//    slash, which is what the frozen client echoes back into the picker.
	body := mkdir("/photos", "newdir")
	if body["code"] != float64(200) {
		t.Fatalf("create: %v", body)
	}
	if body["data"] != "/photos/newdir/" {
		t.Errorf("created path = %v, want /photos/newdir/", body["data"])
	}
	if !strings.Contains(*mkdirBody, "\"path\":\"/photos/newdir\"") {
		t.Errorf("engine mkdir body = %q", *mkdirBody)
	}
}
