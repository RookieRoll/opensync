package engines

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// authStore answers the one query requireTaoSync makes: the built-in engine row.
type authStore struct{ engineType, systemKey string }

func (s authStore) QueryRows(query string, args ...any) ([]map[string]any, error) {
	if strings.Contains(query, "from alist_list") {
		return []map[string]any{{
			"id": int64(1), "remark": nil, "url": "taosync://internal", "userName": "TaoSync",
			"token": nil, "engineType": s.engineType, "systemKey": s.systemKey,
			"protected": int64(1), "createTime": int64(0), "copyConcurrency": int64(5),
		}}, nil
	}
	return nil, nil
}

func (s authStore) Exec(string, ...any) (int64, error)  { return 1, nil }
func (s authStore) Insert(string, ...any) (int64, error) { return 1, nil }

// authPeer is the synthetic Aliyun authorization service.
type authPeer struct {
	*httptest.Server
	mode   string
	claims int32
	polls  int32
}

func newAuthPeer(t *testing.T, mode string) *authPeer {
	t.Helper()
	peer := &authPeer{mode: mode}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/aliyun/sessions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if mode == "create-fails" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("{\"message\":\"boom\"}"))
			return
		}
		_, _ = w.Write([]byte("{\"session_id\":\"s1\",\"poll_token\":\"p1\",\"qr_code\":\"qr-1\"," +
			"\"expires_in\":120,\"poll_interval\":3,\"authorization_url\":\"https://auth.example/start\"}"))
	})
	mux.HandleFunc("GET /v1/aliyun/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("X-Authorization-Session") != "p1" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("{\"message\":\"bad poll token\"}"))
			return
		}
		switch mode {
		case "error":
			_, _ = w.Write([]byte("{\"status\":\"error\",\"message\":\"user denied\"}"))
		case "unknown":
			_, _ = w.Write([]byte("{\"status\":\"nonsense\"}"))
		default:
			if atomic.AddInt32(&peer.polls, 1) == 1 {
				_, _ = w.Write([]byte("{\"status\":\"pending\",\"expires_in\":100}"))
				return
			}
			_, _ = w.Write([]byte("{\"status\":\"authorized\"}"))
		}
	})
	mux.HandleFunc("POST /v1/aliyun/sessions/{id}/claim", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&peer.claims, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"refresh_token\":\"refresh\",\"refresh_proof\":\"proof\"," +
			"\"access_token\":\"access\",\"client_id\":\"client\",\"expires_in\":7200}"))
	})
	peer.Server = httptest.NewServer(mux)
	t.Cleanup(peer.Close)
	return peer
}

// authService wires a Service at the peer with a clean session table.
func authService(peer *authPeer) *Service {
	authSessions.mutex.Lock()
	authSessions.items = map[string]*authSession{}
	authSessions.mutex.Unlock()
	service := New(authStore{engineType: "taosync", systemKey: "taosync"}, "app-secret")
	service.SetAuthServer(peer.URL)
	service.SetClient(peer.Client())
	return service
}

// TestAliyunAuthStartAndAuthorize walks the whole scan flow: pending, then
// authorized, then the claim that can only be redeemed once.
func TestAliyunAuthStartAndAuthorize(t *testing.T) {
	peer := newAuthPeer(t, "authorize")
	service := authService(peer)
	ctx := context.Background()

	started, err := service.AliyunAuthStart(ctx, 1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if started["status"] != "pending" || started["qrCode"] != "qr-1" ||
		started["expiresIn"] != int64(120) || started["pollInterval"] != int64(3) ||
		started["authorizationUrl"] != "https://auth.example/start" {
		t.Fatalf("start payload = %v", started)
	}
	handle, _ := started["handle"].(string)
	if handle == "" {
		t.Fatal("start must return a handle")
	}

	pending, err := service.AliyunAuthPoll(ctx, 1, handle)
	if err != nil {
		t.Fatalf("poll pending: %v", err)
	}
	if pending["status"] != "pending" || pending["expiresIn"] != int64(100) {
		t.Fatalf("pending = %v", pending)
	}

	authorized, err := service.AliyunAuthPoll(ctx, 1, handle)
	if err != nil {
		t.Fatalf("poll authorized: %v", err)
	}
	if authorized["status"] != "authorized" {
		t.Fatalf("authorized = %v", authorized)
	}
	config, _ := authorized["config"].(map[string]any)
	if config["auth_mode"] != "service" || config["client_secret"] != "" ||
		config["refresh_token"] != "refresh" || config["refresh_proof"] != "proof" ||
		config["access_token"] != "access" || config["client_id"] != "client" {
		t.Fatalf("config = %v", config)
	}
	if expires, ok := config["expires_at"].(int64); !ok || expires <= time.Now().Unix() {
		t.Fatalf("expires_at = %v", config["expires_at"])
	}

	// The claim is redeemed once; the handle is dropped afterwards.
	if _, err := service.AliyunAuthPoll(ctx, 1, handle); err == nil ||
		!strings.Contains(err.Error(), "not found or expired") {
		t.Fatalf("second claim = %v", err)
	}
	if got := atomic.LoadInt32(&peer.claims); got != 1 {
		t.Fatalf("claims = %d, want 1", got)
	}
}

func TestAliyunAuthErrorStateIsPropagatedAndDropped(t *testing.T) {
	peer := newAuthPeer(t, "error")
	service := authService(peer)
	ctx := context.Background()
	started, err := service.AliyunAuthStart(ctx, 1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	handle := started["handle"].(string)
	if _, err := service.AliyunAuthPoll(ctx, 1, handle); err == nil ||
		!strings.Contains(err.Error(), "user denied") {
		t.Fatalf("error state = %v", err)
	}
	if _, err := service.AliyunAuthPoll(ctx, 1, handle); err == nil ||
		!strings.Contains(err.Error(), "not found or expired") {
		t.Fatalf("an errored session must be dropped: %v", err)
	}
	if got := atomic.LoadInt32(&peer.claims); got != 0 {
		t.Fatalf("claims = %d, want 0", got)
	}
}

func TestAliyunAuthRejectsUnknownState(t *testing.T) {
	peer := newAuthPeer(t, "unknown")
	service := authService(peer)
	ctx := context.Background()
	started, err := service.AliyunAuthStart(ctx, 1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := service.AliyunAuthPoll(ctx, 1, started["handle"].(string)); err == nil ||
		!strings.Contains(err.Error(), "unknown Aliyun authorization status") {
		t.Fatalf("unknown state = %v", err)
	}
}

func TestAliyunAuthReportsServiceFailures(t *testing.T) {
	peer := newAuthPeer(t, "create-fails")
	service := authService(peer)
	if _, err := service.AliyunAuthStart(context.Background(), 1); err == nil ||
		!strings.Contains(err.Error(), "Aliyun authorization service failed: boom") {
		t.Fatalf("creation failure = %v", err)
	}
}

func TestAliyunAuthRequiresHTTPSExceptOnLoopback(t *testing.T) {
	peer := newAuthPeer(t, "authorize")
	service := authService(peer)
	service.SetAuthServer("http://auth.example")
	if _, err := service.AliyunAuthStart(context.Background(), 1); err == nil ||
		!strings.Contains(err.Error(), "must use HTTPS") {
		t.Fatalf("plain http = %v", err)
	}
	service.SetAuthServer("")
	if _, err := service.AliyunAuthStart(context.Background(), 1); err == nil ||
		!strings.Contains(err.Error(), "not configured") {
		t.Fatalf("unconfigured = %v", err)
	}
}

// TestAliyunAuthExpiredSessionsAreCleaned proves the sweep drops an entry whose
// deadline passed and that a stale handle can no longer be polled.
func TestAliyunAuthExpiredSessionsAreCleaned(t *testing.T) {
	peer := newAuthPeer(t, "authorize")
	service := authService(peer)
	authSessions.mutex.Lock()
	authSessions.items["stale"] = &authSession{engineID: 1, expires: time.Now().Add(-time.Second)}
	authSessions.mutex.Unlock()

	service.cleanupSessions()
	authSessions.mutex.Lock()
	_, present := authSessions.items["stale"]
	authSessions.mutex.Unlock()
	if present {
		t.Fatal("an expired session must be swept")
	}
	if _, err := service.AliyunAuthPoll(context.Background(), 1, "stale"); err == nil ||
		!strings.Contains(err.Error(), "not found or expired") {
		t.Fatalf("stale handle = %v", err)
	}

	// A handle minted for one engine is not usable from another.
	started, err := service.AliyunAuthStart(context.Background(), 1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := service.AliyunAuthPoll(context.Background(), 2, started["handle"].(string)); err == nil ||
		!strings.Contains(err.Error(), "not found or expired") {
		t.Fatalf("cross-engine handle = %v", err)
	}
}
