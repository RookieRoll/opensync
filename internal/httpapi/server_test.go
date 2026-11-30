package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"taosync/internal/auth"
	"taosync/internal/config"
	"taosync/internal/programupdate"
	"taosync/internal/repository"
	"taosync/internal/settings"
	"taosync/internal/webfs"
)

const testPassword = "Test-Passw0rd"

// fixture is one fully wired server over a temporary data directory.
type fixture struct {
	server *Server
	store  *repository.Store
	config *config.Config
	update *programupdate.Service
	http   *httptest.Server
}

// ensureDataDir creates the data directory a fixture needs before loading config.
func ensureDataDir(cfg *config.Config) error {
	return os.MkdirAll(filepath.Dir(cfg.DBPath()), 0o755)
}

// chdir moves the working directory for a test and restores it afterwards.
func chdir(dir string, t *testing.T) (string, error) {
	previous, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if err := os.Chdir(dir); err != nil {
		return "", err
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })
	return previous, nil
}

// newTestServer wraps a handler in an httptest server.
func newTestServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

// stringPtr is shared with the job contract tests.
func stringPtr(value string) *string { return &value }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	cfg, err := config.Load(config.Options{DataDir: filepath.Join(dir, "data"), Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	store, err := repository.Open(cfg.DBPath())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := repository.Migrate(store.DB(), cfg.Password(), config.DefaultPassword,
		auth.HashPasswordDefault); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// Replace the generated password with the fixture password so tests are stable.
	hash, err := auth.HashPasswordDefault(testPassword)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if _, err := store.Exec("update user_list set passwd=? where userName='admin'", hash); err != nil {
		t.Fatalf("seed password: %v", err)
	}

	catalogue, err := settings.LoadCatalogue(filepath.Join("..", "..", "locales"))
	if err != nil {
		t.Fatalf("load locales: %v", err)
	}
	// The language file and https.pem live under the data directory.
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })

	languages := settings.NewLanguageStore(catalogue)
	// The update engine never reaches the network in a test: every trust document
	// is answered by the fixture, and the default answer is "unreachable".
	updateService := programupdate.New(programupdate.Options{Version: "1.0.0", Target: "linux-amd64"})
	updateService.SetFetch(func(context.Context, string) ([]byte, error) {
		return nil, errors.New("no trust origin")
	})
	server := New(Deps{
		Config:    cfg,
		Store:     store,
		Languages: languages,
		Logger:    log.New(io.Discard, "", 0),
		HTTPS:     NewHTTPSListener(filepath.Join(dir, "data", "https.pem"), cfg.Port(), 8025, nil),
		Static:    webfs.Handler(),
		Update:    updateService,
	})
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	return &fixture{server: server, store: store, config: cfg, update: updateService, http: httpServer}
}

// call performs one API request.
func (f *fixture) call(t *testing.T, method, path string, body any, headers map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, f.http.URL+path, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := f.http.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var envelope map[string]any
	if len(raw) > 0 && raw[0] == '{' {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Fatalf("%s %s: body is not JSON: %s", method, path, raw)
		}
	}
	return resp, envelope
}

// login authenticates and returns the session cookie.
func (f *fixture) login(t *testing.T) *http.Cookie {
	t.Helper()
	resp, envelope := f.call(t, http.MethodPost, "/svr/noAuth/login",
		map[string]any{"userName": "admin", "passwd": testPassword}, nil)
	if code := envelope["code"]; code != float64(200) {
		t.Fatalf("login failed: %v", envelope)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == auth.CookieHTTP {
			return cookie
		}
	}
	t.Fatalf("login did not set %s", auth.CookieHTTP)
	return nil
}

func cookieHeader(cookie *http.Cookie) map[string]string {
	return map[string]string{"Cookie": cookie.Name + "=" + cookie.Value}
}

// TestLoginSetsSessionAndRejectsBadPassword covers the login contract.
func TestLoginSetsSessionAndRejectsBadPassword(t *testing.T) {
	f := newFixture(t)
	resp, envelope := f.call(t, http.MethodPost, "/svr/noAuth/login",
		map[string]any{"userName": "admin", "passwd": testPassword}, nil)
	if resp.StatusCode != http.StatusOK || envelope["code"] != float64(200) {
		t.Fatalf("login = %d %v", resp.StatusCode, envelope)
	}
	data, _ := envelope["data"].(map[string]any)
	if data["userName"] != "admin" {
		t.Fatalf("login data = %v", data)
	}
	if _, leaked := data["passwd"]; leaked {
		t.Fatalf("login leaked the password digest: %v", data)
	}
	if len(resp.Cookies()) == 0 || resp.Cookies()[0].Name != auth.CookieHTTP {
		t.Fatalf("cookies = %v", resp.Cookies())
	}

	resp, envelope = f.call(t, http.MethodPost, "/svr/noAuth/login",
		map[string]any{"userName": "admin", "passwd": "wrong"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("wrong password HTTP status = %d, want 200", resp.StatusCode)
	}
	if envelope["code"] != float64(500) || envelope["msg"] == "" {
		t.Fatalf("wrong password envelope = %v", envelope)
	}
	if len(resp.Cookies()) != 0 {
		t.Fatalf("failed login set a cookie: %v", resp.Cookies())
	}
}

// TestBusinessUnauthorizedIsHTTP200 covers the frozen _unauthorized branch.
func TestBusinessUnauthorizedIsHTTP200(t *testing.T) {
	f := newFixture(t)

	resp, envelope := f.call(t, http.MethodGet, "/svr/user", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no cookie: HTTP status = %d, want 200", resp.StatusCode)
	}
	if envelope["code"] != float64(401) {
		t.Fatalf("no cookie: code = %v, want 401", envelope["code"])
	}
	if envelope["msg"] != "请登录" {
		t.Fatalf("no cookie: msg = %v, want 请登录", envelope["msg"])
	}

	stale := map[string]string{"Cookie": auth.CookieHTTP + "=2|1:0|10:1|8:tao_sync|2:e30=|deadbeef"}
	resp, envelope = f.call(t, http.MethodGet, "/svr/user", nil, stale)
	if resp.StatusCode != http.StatusOK || envelope["code"] != float64(401) {
		t.Fatalf("stale cookie = %d %v", resp.StatusCode, envelope)
	}
	if envelope["msg"] != "登录失效" {
		t.Fatalf("stale cookie: msg = %v, want 登录失效", envelope["msg"])
	}
}

// TestInvalidAuthorizationIsHTTP401 covers the one case that must use HTTP 401.
func TestInvalidAuthorizationIsHTTP401(t *testing.T) {
	f := newFixture(t)
	resp, envelope := f.call(t, http.MethodGet, "/svr/user", nil,
		map[string]string{"Authorization": "t-" + repeat("0", 64)})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("HTTP status = %d, want 401", resp.StatusCode)
	}
	if envelope["code"] != float64(401) {
		t.Fatalf("code = %v, want 401", envelope["code"])
	}
	if envelope["msg"] != "API 密钥无效或已禁用" {
		t.Fatalf("msg = %v", envelope["msg"])
	}

	// A malformed Authorization header never falls back to the session cookie.
	cookie := f.login(t)
	headers := cookieHeader(cookie)
	headers["Authorization"] = "not-a-key"
	resp, envelope = f.call(t, http.MethodGet, "/svr/user", nil, headers)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("malformed Authorization: HTTP status = %d, want 401", resp.StatusCode)
	}
}

// TestGeneralAPIKeyGrantsAccess covers the administrator (general) key.
func TestGeneralAPIKeyGrantsAccess(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	_, envelope := f.call(t, http.MethodPut, "/svr/settings/api-key",
		map[string]any{"action": "enable", "scope": "general"}, cookieHeader(cookie))
	key, _ := envelope["data"].(map[string]any)["key"].(string)
	if key == "" {
		t.Fatalf("no key issued: %v", envelope)
	}

	resp, envelope := f.call(t, http.MethodGet, "/svr/settings", nil, map[string]string{"Authorization": key})
	if resp.StatusCode != http.StatusOK || envelope["code"] != float64(200) {
		t.Fatalf("general key GET /svr/settings = %d %v", resp.StatusCode, envelope)
	}
	// The general key also reaches /svr/job (frozen Job.authenticated_user falls back
	// to the general resolver for keys without the tx- prefix).
	_, envelope = f.call(t, http.MethodGet, "/svr/job", nil, map[string]string{"Authorization": key})
	if envelope["code"] != float64(200) {
		t.Fatalf("general key GET /svr/job = %v, want success", envelope)
	}
}

// TestExecutionAPIKeyIsScopedToManualTrigger covers the execution key.
func TestExecutionAPIKeyIsScopedToManualTrigger(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	_, envelope := f.call(t, http.MethodPut, "/svr/settings/api-key",
		map[string]any{"action": "enable", "scope": "execute"}, cookieHeader(cookie))
	data, _ := envelope["data"].(map[string]any)
	key, _ := data["key"].(string)
	if key == "" || key[:3] != "tx-" {
		t.Fatalf("unexpected execution key %q (%v)", key, envelope)
	}

	// The one allowed action passes authentication (it then fails as not implemented).
	resp, envelope := f.call(t, http.MethodPut, "/svr/job", map[string]any{"pause": nil, "id": 1},
		map[string]string{"Authorization": key})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("execution key trigger: HTTP status = %d, want 200", resp.StatusCode)
	}
	if envelope["code"] != float64(500) {
		t.Fatalf("execution key trigger should reach the handler: %v", envelope)
	}

	// Every other action is rejected with HTTP 401.
	for _, attempt := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/svr/job", nil},
		{http.MethodPut, "/svr/job", map[string]any{"pause": true, "id": 1}},
		{http.MethodPut, "/svr/job", map[string]any{"pause": nil, "id": 1, "extra": 1}},
		{http.MethodGet, "/svr/user", nil},
	} {
		resp, _ := f.call(t, attempt.method, attempt.path, attempt.body,
			map[string]string{"Authorization": key})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s with the execution key = %d, want 401",
				attempt.method, attempt.path, resp.StatusCode)
		}
	}
}

// TestPasswordChangeInvalidatesSession proves sv is derived from the digest.
func TestPasswordChangeInvalidatesSession(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	_, envelope := f.call(t, http.MethodPut, "/svr/user",
		map[string]any{"passwd": "New-Passw0rd", "oldPasswd": testPassword}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("change password: %v", envelope)
	}
	_, envelope = f.call(t, http.MethodGet, "/svr/user", nil, cookieHeader(cookie))
	if envelope["code"] != float64(401) {
		t.Fatalf("old cookie still valid: %v", envelope)
	}

	resp, envelope := f.call(t, http.MethodPost, "/svr/noAuth/login",
		map[string]any{"userName": "admin", "passwd": "New-Passw0rd"}, nil)
	if resp.StatusCode != http.StatusOK || envelope["code"] != float64(200) {
		t.Fatalf("login with the new password failed: %v", envelope)
	}
}

// TestAcceptLanguageIsPerRequest proves no global language leaks between requests.
func TestAcceptLanguageIsPerRequest(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)

	// The Android installer is the remaining gap, and it answers with a localized
	// unsupported-update text.
	_, chinese := f.call(t, http.MethodGet, "/svr/settings/update/online/install", nil,
		merge(cookieHeader(cookie), map[string]string{"Accept-Language": "zh-CN"}))
	_, english := f.call(t, http.MethodGet, "/svr/settings/update/online/install", nil,
		merge(cookieHeader(cookie), map[string]string{"Accept-Language": "en"}))

	zhMsg, _ := chinese["msg"].(string)
	enMsg, _ := english["msg"].(string)
	if zhMsg == enMsg || zhMsg == "" {
		t.Fatalf("messages not localized per request: zh=%q en=%q", zhMsg, enMsg)
	}

	// Concurrent requests with different languages must not interfere.
	done := make(chan string, 2)
	for _, lang := range []string{"zh-CN", "en"} {
		go func(lang string) {
			_, envelope := f.call(t, http.MethodGet, "/svr/settings/update/online/install", nil,
				merge(cookieHeader(cookie), map[string]string{"Accept-Language": lang}))
			msg, _ := envelope["msg"].(string)
			done <- msg
		}(lang)
	}
	first := <-done
	second := <-done
	if first == second {
		t.Fatalf("concurrent languages collided: %q", first)
	}
}

// TestLanguageEndpointRoundTrip covers GET/POST /svr/language.
func TestLanguageEndpointRoundTrip(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	_, envelope := f.call(t, http.MethodGet, "/svr/language", nil, cookieHeader(cookie))
	if envelope["data"] != "zh_CN" {
		t.Fatalf("default language = %v, want zh_CN", envelope["data"])
	}
	_, envelope = f.call(t, http.MethodPost, "/svr/language",
		map[string]any{"language": "en"}, cookieHeader(cookie))
	if envelope["data"] != "en" {
		t.Fatalf("saved language = %v, want en", envelope["data"])
	}
	content, err := os.ReadFile(settings.LanguageFile)
	if err != nil {
		t.Fatalf("read language file: %v", err)
	}
	if string(content) != "en" {
		t.Fatalf("language file = %q, want en", content)
	}
}

// TestSettingsRoundTrip covers GET/PUT /svr/settings.
func TestSettingsRoundTrip(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)
	_, envelope := f.call(t, http.MethodGet, "/svr/settings", nil, cookieHeader(cookie))
	data, _ := envelope["data"].(map[string]any)
	if data["timeout"] != float64(72) || data["anonymous_stats"] != true {
		t.Fatalf("settings = %v", data)
	}
	_, envelope = f.call(t, http.MethodPut, "/svr/settings", map[string]any{
		"settings": map[string]any{"timeout": 90, "anonymous_stats": false},
	}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("update settings: %v", envelope)
	}
	updated, _ := envelope["data"].(map[string]any)
	if updated["timeout"] != float64(90) || updated["anonymous_stats"] != false {
		t.Fatalf("updated settings = %v", updated)
	}
	_, envelope = f.call(t, http.MethodPut, "/svr/settings", map[string]any{
		"settings": map[string]any{"timeout": "not-a-number"},
	}, cookieHeader(cookie))
	if envelope["code"] != float64(500) {
		t.Fatalf("invalid setting accepted: %v", envelope)
	}
}

// TestReadOnlyEndpoints covers the endpoints W1 implements for reading.
func TestReadOnlyEndpoints(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)

	if _, err := f.store.Exec("insert into job_group(name, sortOrder) values ('G', 0)"); err != nil {
		t.Fatalf("seed group: %v", err)
	}
	_, envelope := f.call(t, http.MethodGet, "/svr/job/groups", nil, cookieHeader(cookie))
	data, _ := envelope["data"].(map[string]any)
	if groups, _ := data["groups"].([]any); len(groups) != 1 {
		t.Fatalf("groups = %v", data)
	}

	_, envelope = f.call(t, http.MethodGet, "/svr/job/links", nil, cookieHeader(cookie))
	data, _ = envelope["data"].(map[string]any)
	if _, ok := data["rules"]; !ok {
		t.Fatalf("links overview = %v", data)
	}

	if _, err := f.store.Exec("insert into notify(enable, method, params) values (1, 1, '{}')"); err != nil {
		t.Fatalf("seed notify: %v", err)
	}
	_, envelope = f.call(t, http.MethodGet, "/svr/notify", nil, cookieHeader(cookie))
	if rows, _ := envelope["data"].([]any); len(rows) != 1 {
		t.Fatalf("notify list = %v", envelope)
	}
	_, envelope = f.call(t, http.MethodDelete, "/svr/notify", map[string]any{"notifyId": 1}, cookieHeader(cookie))
	if envelope["code"] != float64(200) {
		t.Fatalf("notify delete = %v", envelope)
	}
	var remaining int
	if err := f.store.DB().QueryRow("select count(*) from notify").Scan(&remaining); err != nil {
		t.Fatalf("count notify: %v", err)
	} else if remaining != 0 {
		t.Fatalf("notify rows = %d, want 0", remaining)
	}
}

// TestUnimplementedEndpointsAreExplicit proves a gap never looks like success.
func TestUnimplementedEndpointsAreExplicit(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(t)

	attempts := []struct {
		method string
		path   string
		body   any
	}{
		// With the job domain (W1) and the storage/notify/update controllers
		// (W8) merged, the only route left is the Android installer, retired by
		// v0.2 and refused with an explicit message.
		{http.MethodGet, "/svr/settings/update/online/install", nil},
	}
	for _, attempt := range attempts {
		resp, envelope := f.call(t, attempt.method, attempt.path, attempt.body, cookieHeader(cookie))
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s %s: HTTP status = %d, want 200", attempt.method, attempt.path, resp.StatusCode)
			continue
		}
		if envelope["code"] != float64(500) {
			t.Errorf("%s %s: code = %v, want 500", attempt.method, attempt.path, envelope["code"])
			continue
		}
		msg, _ := envelope["msg"].(string)
		if msg == "" || msg == "操作成功" {
			t.Errorf("%s %s: not-implemented message missing: %q", attempt.method, attempt.path, msg)
		}
	}
}

// TestStaticIndexIsNoStore covers the index and asset caching rules.
func TestStaticIndexIsNoStore(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/", "/index.html"} {
		resp, _ := f.call(t, http.MethodGet, path, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d", path, resp.StatusCode)
		}
		if cache := resp.Header.Get("Cache-Control"); cache != "no-store" {
			t.Fatalf("%s: Cache-Control = %q, want no-store", path, cache)
		}
	}
	// A missing asset is a 404, never index.html.
	resp, _ := f.call(t, http.MethodGet, "/assets/missing-abc12345.js", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing asset: status = %d, want 404", resp.StatusCode)
	}
	// An unknown SPA route falls back to index.html.
	resp, _ = f.call(t, http.MethodGet, "/home/task", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SPA route: status = %d, want 200", resp.StatusCode)
	}
	// An unknown /svr/ path is a 404, not the SPA.
	resp, _ = f.call(t, http.MethodGet, "/svr/nope", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown /svr path: status = %d, want 404", resp.StatusCode)
	}
}

// TestThrottleAfterRepeatedFailures covers the frozen login lockout.
func TestThrottleAfterRepeatedFailures(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 5; i++ {
		f.call(t, http.MethodPost, "/svr/noAuth/login",
			map[string]any{"userName": "admin", "passwd": "wrong"}, nil)
	}
	// Even the correct password is refused while the window is full.
	_, envelope := f.call(t, http.MethodPost, "/svr/noAuth/login",
		map[string]any{"userName": "admin", "passwd": testPassword}, nil)
	if envelope["code"] != float64(500) {
		t.Fatalf("expected the lockout, got %v", envelope)
	}
	msg, _ := envelope["msg"].(string)
	if msg == "" || msg == "密码错误" {
		t.Fatalf("lockout message = %q", msg)
	}
}

func repeat(value string, count int) string {
	out := make([]byte, 0, count*len(value))
	for i := 0; i < count; i++ {
		out = append(out, value...)
	}
	return string(out)
}

func merge(left, right map[string]string) map[string]string {
	out := make(map[string]string, len(left)+len(right))
	for key, value := range left {
		out[key] = value
	}
	for key, value := range right {
		out[key] = value
	}
	return out
}

var (
	_ = sql.ErrNoRows
	_ = time.Now
)
