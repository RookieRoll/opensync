package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// openListDouble answers the two calls engine construction makes: the identity
// probe and one directory level.
func openListDouble(t *testing.T) *httptest.Server {
	t.Helper()
	peer, _ := openListDoubleCalls(t)
	return peer
}

// openListDoubleCalls also returns a pointer to the last /api/fs/mkdir body, so a
// test can prove what the engine actually asked the peer to create.
func openListDoubleCalls(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	mkdirBody := ""
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/me":
			_, _ = w.Write([]byte("{\"code\":200,\"data\":{\"username\":\"tester\"}}"))
		case "/api/fs/list":
			_, _ = w.Write([]byte("{\"code\":200,\"data\":{\"content\":[{\"name\":\"photos\",\"is_dir\":true}],\"total\":1}}"))
		case "/api/fs/mkdir":
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
			mkdirBody = string(raw)
			_, _ = w.Write([]byte("{\"code\":200,\"data\":{}}"))
		default:
			_, _ = w.Write([]byte("{\"code\":200,\"data\":{}}"))
		}
	}))
	t.Cleanup(peer.Close)
	return peer, &mkdirBody
}

// TestAlistCRUD covers /svr/alist: list, add (which proves the token through
// /api/me), update, browse and delete, plus the frozen guard rails.
func TestAlistCRUD(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	headers := cookieHeader(cookie)
	headers["Accept-Language"] = "en"
	peer := openListDouble(t)

	_, envelope := f.call(t, http.MethodGet, "/svr/alist", nil, headers)
	list, _ := envelope["data"].([]any)
	if len(list) != 1 {
		t.Fatalf("initial engines = %v, want only the built-in engine", envelope["data"])
	}
	builtin, _ := list[0].(map[string]any)
	if builtin["engineType"] != "taosync" || builtin["displayName"] != "opensync" || builtin["directoryCount"] != float64(0) {
		t.Fatalf("built-in engine = %v", builtin)
	}
	if _, present := builtin["token"]; present {
		t.Fatal("the list must never carry a token")
	}

	created, envelope := f.call(t, http.MethodPost, "/svr/alist", map[string]any{
		"url": peer.URL + "/", "token": "secret-token", "remark": "peer",
	}, headers)
	if created.StatusCode != http.StatusOK || envelope["code"] != float64(200) {
		t.Fatalf("add engine: %v", envelope)
	}
	rows, err := f.store.QueryRows("select id, userName, url, engineType from alist_list where remark='peer'")
	if err != nil || len(rows) != 1 {
		t.Fatalf("persisted engine: %v %v", rows, err)
	}
	if rows[0]["userName"] != "tester" {
		t.Fatalf("userName = %v, want the /api/me identity", rows[0]["userName"])
	}
	if !strings.HasSuffix(rows[0]["url"].(string), strconv.Itoa(peerPort(peer))) {
		t.Fatalf("url = %v", rows[0]["url"])
	}
	if rows[0]["engineType"] != "alist" {
		t.Fatalf("engineType = %v, want the persisted default 'alist'", rows[0]["engineType"])
	}
	alistID := rows[0]["id"].(int64)

	// Changing the address without a token is refused: the stored credential must
	// never follow a rewritten URL.
	_, envelope = f.call(t, http.MethodPut, "/svr/alist", map[string]any{
		"id": alistID, "url": peer.URL + "/v2", "remark": "peer",
	}, headers)
	if envelope["msg"] != "Token is required when address changes" {
		t.Fatalf("address change without token: %v", envelope)
	}

	_, envelope = f.call(t, http.MethodPut, "/svr/alist", map[string]any{
		"id": alistID, "url": peer.URL, "remark": "renamed",
	}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("update engine: %v", envelope)
	}

	_, envelope = f.call(t, http.MethodGet, "/svr/alist?alistId="+strconv.FormatInt(alistID, 10)+"&path=/", nil, headers)
	entries, _ := envelope["data"].([]any)
	if len(entries) != 1 {
		t.Fatalf("directory listing = %v", envelope["data"])
	}

	builtinID := builtin["id"].(float64)
	_, envelope = f.call(t, http.MethodDelete, "/svr/alist", map[string]any{"id": builtinID}, headers)
	if envelope["msg"] != "The built-in opensync engine cannot be edited or deleted" {
		t.Fatalf("delete built-in: %v", envelope)
	}
	_, envelope = f.call(t, http.MethodDelete, "/svr/alist", map[string]any{"id": alistID}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("delete engine: %v", envelope)
	}
}

func TestStorageMountCRUD(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	headers := cookieHeader(cookie)
	headers["Accept-Language"] = "en"

	_, envelope := f.call(t, http.MethodGet, "/svr/storage?types=1", nil, headers)
	types, _ := envelope["data"].([]any)
	if len(types) != 5 || types[4] != "crypt" {
		t.Fatalf("driver types = %v", envelope["data"])
	}
	_, envelope = f.call(t, http.MethodGet, "/svr/storage?action=unknown", nil, headers)
	if envelope["msg"] != "unknown storage action" {
		t.Fatalf("unknown action = %v", envelope)
	}

	root := t.TempDir()
	_, envelope = f.call(t, http.MethodPost, "/svr/storage", map[string]any{
		"engineId": 1, "name": "local-root", "driverType": "local",
		"config": map[string]any{"root_path": root},
	}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("add mount: %v", envelope)
	}
	rows, err := f.store.QueryRows("select id, name, driverType, enabled, config from storage_mount")
	if err != nil || len(rows) != 1 {
		t.Fatalf("persisted mount: %v %v", rows, err)
	}
	mountID := rows[0]["id"].(int64)

	_, envelope = f.call(t, http.MethodGet, "/svr/storage?engineId=1", nil, headers)
	mounts, _ := envelope["data"].([]any)
	if len(mounts) != 1 {
		t.Fatalf("mount list = %v", envelope["data"])
	}
	payload, _ := mounts[0].(map[string]any)
	if _, present := payload["secretState"]; !present {
		t.Fatalf("mount payload = %v", payload)
	}

	// A second directory with the same name is refused (case-insensitively).
	_, envelope = f.call(t, http.MethodPost, "/svr/storage", map[string]any{
		"engineId": 1, "name": "LOCAL-ROOT", "driverType": "local",
		"config": map[string]any{"root_path": root},
	}, headers)
	if envelope["msg"] != "a storage directory with the same name already exists" {
		t.Fatalf("duplicate name: %v", envelope)
	}

	// A name may not carry a separator.
	_, envelope = f.call(t, http.MethodPost, "/svr/storage", map[string]any{
		"engineId": 1, "name": "a/b", "driverType": "local",
		"config": map[string]any{"root_path": root},
	}, headers)
	if envelope["msg"] != "invalid storage directory name" {
		t.Fatalf("invalid name: %v", envelope)
	}

	_, envelope = f.call(t, http.MethodPut, "/svr/storage", map[string]any{
		"id": mountID, "copyConcurrency": 9,
	}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("update concurrency: %v", envelope)
	}
	if rows, _ := f.store.QueryRows("select copyConcurrency from storage_mount where id=?", mountID); rows[0]["copyConcurrency"] != int64(9) {
		t.Fatalf("copyConcurrency = %v", rows[0])
	}
	_, envelope = f.call(t, http.MethodPut, "/svr/storage", map[string]any{
		"id": mountID, "copyConcurrency": 0,
	}, headers)
	if envelope["msg"] != "copy concurrency must be an integer between 1 and 100" {
		t.Fatalf("invalid concurrency: %v", envelope)
	}

	_, envelope = f.call(t, http.MethodDelete, "/svr/storage", map[string]any{"id": mountID}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("delete mount: %v", envelope)
	}
	if rows, _ := f.store.QueryRows("select id from storage_mount"); len(rows) != 0 {
		t.Fatalf("mount rows after delete = %v", rows)
	}
}

func TestNotifyAddAndTestSend(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	headers := cookieHeader(cookie)
	headers["Accept-Language"] = "en"

	var seenMethod, seenPath, seenBody string
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethod = r.Method
		seenPath = r.URL.Path
		raw := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(raw)
		seenBody = string(raw)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
	}))
	defer receiver.Close()
	// The provider client is built lazily; point it at the synthetic receiver.
	f.server.notifySvc.SetClient(receiver.Client())

	params, _ := json.Marshal(map[string]any{
		"url": receiver.URL + "/notify", "method": "POST", "contentType": "application/json",
		"needContent": true, "titleName": "title", "contentName": "content",
	})
	payload := map[string]any{
		"enable": 1, "method": 0, "params": string(params), "remark": "peer",
	}
	_, envelope := f.call(t, http.MethodPost, "/svr/notify", map[string]any{"notify": payload}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("add notify: %v", envelope)
	}
	rows, err := f.store.QueryRows("select id, enable, method, onlyFailed, remark from notify")
	if err != nil || len(rows) != 1 {
		t.Fatalf("persisted notify: %v %v", rows, err)
	}
	if rows[0]["onlyFailed"] != int64(0) {
		t.Fatalf("onlyFailed default = %v", rows[0]["onlyFailed"])
	}

	// A test send omits "enable" and must actually reach the receiver.
	_, envelope = f.call(t, http.MethodPost, "/svr/notify", map[string]any{"notify": map[string]any{
		"method": 0, "params": string(params),
	}}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("test notify: %v", envelope)
	}
	if seenMethod != "POST" || seenPath != "/notify" {
		t.Fatalf("receiver saw %s %s", seenMethod, seenPath)
	}
	if !strings.Contains(seenBody, "opensync Test") {
		t.Fatalf("receiver body = %q", seenBody)
	}

	_, envelope = f.call(t, http.MethodPut, "/svr/notify", map[string]any{
		"notifyId": rows[0]["id"], "enable": 0,
	}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("toggle notify: %v", envelope)
	}
	if rows, _ := f.store.QueryRows("select enable from notify"); rows[0]["enable"] != int64(0) {
		t.Fatalf("enable after toggle = %v", rows[0]["enable"])
	}

	_, envelope = f.call(t, http.MethodPost, "/svr/notify", map[string]any{"notify": map[string]any{
		"enable": 1, "method": 0, "params": string(params), "onlyFailed": 5,
	}}, headers)
	if envelope["msg"] != "Notify only on failure must be either on or off" {
		t.Fatalf("invalid onlyFailed: %v", envelope)
	}

	_, envelope = f.call(t, http.MethodDelete, "/svr/notify", map[string]any{"notifyId": rows[0]["id"]}, headers)
	if envelope["code"] != float64(200) {
		t.Fatalf("delete notify: %v", envelope)
	}
}

func TestUpdateCheckAndReleasesUseLatestJSON(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	headers := cookieHeader(cookie)
	digest := strings.Repeat("a", 64)
	document := "{\"schema\":1,\"version\":\"1.1.0\",\"entries\":[{\"version\":\"1.1.0\"," +
		"\"arch\":\"linux-amd64\",\"sha256\":\"" + digest + "\"}]}"

	f.update.SetFetch(func(_ context.Context, url string) ([]byte, error) {
		if strings.HasSuffix(url, "/latest.json") {
			return []byte(document), nil
		}
		return nil, errors.New("unreachable")
	})

	_, envelope := f.call(t, http.MethodGet, "/svr/settings/update/check", nil, headers)
	check, _ := envelope["data"].(map[string]any)
	if check["checked"] != true || check["latestVersion"] != "1.1.0" || check["hasUpdate"] != true {
		t.Fatalf("check = %v", check)
	}

	_, envelope = f.call(t, http.MethodGet, "/svr/settings/update/releases", nil, headers)
	catalog, _ := envelope["data"].(map[string]any)
	if catalog["target"] != "linux-amd64" || catalog["latestAvailable"] != true {
		t.Fatalf("releases = %v", catalog)
	}

	f.update.SetFetch(func(context.Context, string) ([]byte, error) { return nil, errors.New("unreachable") })
	resp, envelope := f.call(t, http.MethodGet, "/svr/settings/update/releases", nil, headers)
	if resp.StatusCode != http.StatusServiceUnavailable || envelope["code"] != float64(503) {
		t.Fatalf("unreachable releases = %d %v", resp.StatusCode, envelope)
	}
}

// peerPort returns the listening port of a test server.
func peerPort(peer *httptest.Server) int {
	trimmed := strings.TrimPrefix(peer.URL, "http://")
	index := strings.LastIndex(trimmed, ":")
	port, _ := strconv.Atoi(trimmed[index+1:])
	return port
}
