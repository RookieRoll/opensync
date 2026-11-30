package apisrv

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"taosync/internal/statscounter"
	"taosync/internal/trustmanifest"
)

const (
	testSigningSecret = "test-signing-secret-with-32-characters"
	testPushKey       = "trust-push-key-with-32-characters-ok"
)

// fakeAliyun is the only upstream the tests talk to; no real instance is ever contacted.
type fakeAliyun struct {
	server *httptest.Server

	mu        sync.Mutex
	status    string
	authCode  string
	tokenBody map[string]any
}

func newFakeAliyun(t *testing.T) *fakeAliyun {
	t.Helper()
	fake := &fakeAliyun{status: "LoginSuccess", authCode: "qr-auth-code"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/authorize/qrcode", func(w http.ResponseWriter, r *http.Request) {
		writeFakeJSON(w, map[string]any{"sid": "sid-value"})
	})
	mux.HandleFunc("GET /oauth/qrcode/{sid}/status", func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		writeFakeJSON(w, map[string]any{"status": fake.status, "authCode": fake.authCode})
	})
	mux.HandleFunc("POST /oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := map[string]any{}
		_ = json.Unmarshal(raw, &body)
		fake.mu.Lock()
		fake.tokenBody = body
		fake.mu.Unlock()
		writeFakeJSON(w, map[string]any{
			"access_token":  "access-token",
			"refresh_token": "refresh-token",
			"expires_in":    7200,
			"token_type":    "Bearer",
		})
	})
	fake.server = httptest.NewServer(mux)
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *fakeAliyun) setStatus(status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = status
}

func (f *fakeAliyun) lastTokenBody() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokenBody
}

func writeFakeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func testConfig(t *testing.T, fake *fakeAliyun) Config {
	t.Helper()
	directory := t.TempDir()
	return Config{
		Server: ServerConfig{
			Host:             "127.0.0.1",
			Port:             8030,
			PublicBaseURL:    "https://auth.example.com",
			SigningSecret:    testSigningSecret,
			SessionTTL:       300 * time.Second,
			MaxSessionsPerIP: 10,
		},
		Trust: TrustConfig{APIKey: testPushKey},
		Aliyun: AliyunConfig{
			ClientID:       "app-id",
			ClientSecret:   "app-secret",
			AuthorizeURL:   fake.server.URL + "/oauth/authorize",
			TokenURL:       fake.server.URL + "/oauth/access_token",
			QRAuthorizeURL: fake.server.URL + "/oauth/authorize/qrcode",
			QRStatusURL:    fake.server.URL + "/oauth/qrcode/{sid}/status",
			CallbackURL:    "https://auth.example.com/v1/aliyun/callback",
			Scope:          "user:base,file:all:read",
			SigningSecret:  testSigningSecret,
		},
		TrustDatabase: filepath.Join(directory, "trust.db"),
		StatsDatabase: filepath.Join(directory, "sync-stats.db"),
	}
}

func newTestServer(t *testing.T, config Config) (*Server, *httptest.Server) {
	t.Helper()
	totals, err := statscounter.New(config.StatsDatabase)
	if err != nil {
		t.Fatal(err)
	}
	server := New(config, totals, slog.New(slog.DiscardHandler))
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	return server, httpServer
}

func do(t *testing.T, client *http.Client, method, target, body string, headers map[string]string) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func readBody(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func copyFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "apiserver", name))
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(target, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return target
}

var _ = trustmanifest.MaxManifestBytes
