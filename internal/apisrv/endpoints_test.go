package apisrv

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHealthAndSessionFlow(t *testing.T) {
	fake := newFakeAliyun(t)
	fake.setStatus("WaitLogin")
	config := testConfig(t, fake)
	server, httpServer := newTestServer(t, config)
	client := httpServer.Client()

	health := do(t, client, http.MethodGet, httpServer.URL+"/health", "", nil)
	if health.StatusCode != http.StatusOK {
		t.Fatalf("health = %d", health.StatusCode)
	}
	if header := health.Header.Get("X-Frame-Options"); header != "DENY" {
		t.Fatalf("hardening header missing: %q", header)
	}
	healthBody := map[string]any{}
	if err := json.Unmarshal([]byte(readBody(t, health)), &healthBody); err != nil {
		t.Fatal(err)
	}
	if healthBody["status"] != "ok" || healthBody["service"] != "taosync-auth" {
		t.Fatalf("health body = %v", healthBody)
	}

	create := do(t, client, http.MethodPost, httpServer.URL+"/v1/aliyun/sessions", "{}", nil)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d: %s", create.StatusCode, readBody(t, create))
	}
	created := sessionCreateResponse{}
	if err := json.Unmarshal([]byte(readBody(t, create)), &created); err != nil {
		t.Fatal(err)
	}
	if created.Mode != "qrcode" || !strings.HasPrefix(created.QRCode, "data:image/png;base64,") {
		t.Fatalf("create response = %+v", created)
	}
	if created.PollInterval != 2 || created.Status != "pending" || created.ExpiresIn > 300 || created.ExpiresIn < 250 {
		t.Fatalf("create response = %+v", created)
	}

	statusURL := httpServer.URL + "/v1/aliyun/sessions/" + created.SessionID
	sessionHeaders := map[string]string{"X-Authorization-Session": created.PollToken}
	status := do(t, client, http.MethodGet, statusURL, "", sessionHeaders)
	pending := sessionStatusResponse{}
	if err := json.Unmarshal([]byte(readBody(t, status)), &pending); err != nil {
		t.Fatal(err)
	}
	if status.StatusCode != http.StatusOK || pending.Status != "pending" || pending.ProviderStatus != "WaitLogin" {
		t.Fatalf("pending status = %+v (%d)", pending, status.StatusCode)
	}

	claimURL := statusURL + "/claim"
	claim := do(t, client, http.MethodPost, claimURL, "", sessionHeaders)
	if claim.StatusCode != http.StatusAccepted || !strings.Contains(readBody(t, claim), "pending") {
		t.Fatalf("pending claim = %d", claim.StatusCode)
	}

	if wrong := do(t, client, http.MethodGet, statusURL, "", map[string]string{"X-Authorization-Session": "nope"}); wrong.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong token = %d", wrong.StatusCode)
	}
	if unknown := do(t, client, http.MethodGet, httpServer.URL+"/v1/aliyun/sessions/missing", "", sessionHeaders); unknown.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown session = %d", unknown.StatusCode)
	}

	fake.setStatus("LoginSuccess")
	authorized := sessionStatusResponse{}
	response := do(t, client, http.MethodGet, statusURL, "", sessionHeaders)
	if err := json.Unmarshal([]byte(readBody(t, response)), &authorized); err != nil {
		t.Fatal(err)
	}
	if authorized.Status != "authorized" || authorized.ProviderStatus != "LoginSuccess" {
		t.Fatalf("authorized status = %+v", authorized)
	}

	claim = do(t, client, http.MethodPost, claimURL, "", sessionHeaders)
	if claim.StatusCode != http.StatusOK {
		t.Fatalf("claim = %d: %s", claim.StatusCode, readBody(t, claim))
	}
	claimed := claimResponse{}
	if err := json.Unmarshal([]byte(readBody(t, claim)), &claimed); err != nil {
		t.Fatal(err)
	}
	if claimed.Status != "authorized" || claimed.ClientID != "app-id" || claimed.AccessToken != "access-token" ||
		claimed.RefreshToken != "refresh-token" || claimed.TokenType != "Bearer" ||
		claimed.RefreshProof != server.oauth.Proof("refresh-token") {
		t.Fatalf("claim body = %+v", claimed)
	}
	if second := do(t, client, http.MethodPost, claimURL, "", sessionHeaders); second.StatusCode != http.StatusNotFound {
		t.Fatalf("second claim = %d", second.StatusCode)
	}
	if fake.lastTokenBody()["client_secret"] != "app-secret" {
		t.Fatalf("the client secret must stay server side: %v", fake.lastTokenBody())
	}
}

func TestCallbackFlowPagesAndFailures(t *testing.T) {
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	server, httpServer := newTestServer(t, config)
	client := httpServer.Client()

	create := do(t, client, http.MethodPost, httpServer.URL+"/v1/aliyun/sessions", "{}", nil)
	created := sessionCreateResponse{}
	if err := json.Unmarshal([]byte(readBody(t, create)), &created); err != nil {
		t.Fatal(err)
	}
	item, err := server.Sessions().Get(created.SessionID, created.PollToken)
	if err != nil {
		t.Fatal(err)
	}
	callbackURL := httpServer.URL + "/v1/aliyun/callback?state=" + item.State + "&code=auth-code"
	page := do(t, client, http.MethodGet, callbackURL, "", nil)
	if page.StatusCode != http.StatusOK || !strings.Contains(readBody(t, page), "Authorization completed") {
		t.Fatalf("callback page = %d", page.StatusCode)
	}
	claim := do(t, client, http.MethodPost, httpServer.URL+"/v1/aliyun/sessions/"+created.SessionID+"/claim", "",
		map[string]string{"X-Authorization-Session": created.PollToken})
	if claim.StatusCode != http.StatusOK {
		t.Fatalf("claim after callback = %d", claim.StatusCode)
	}

	failing := do(t, client, http.MethodPost, httpServer.URL+"/v1/aliyun/sessions", "{}", nil)
	failingSession := sessionCreateResponse{}
	if err := json.Unmarshal([]byte(readBody(t, failing)), &failingSession); err != nil {
		t.Fatal(err)
	}
	failingItem, err := server.Sessions().Get(failingSession.SessionID, failingSession.PollToken)
	if err != nil {
		t.Fatal(err)
	}
	denied := do(t, client, http.MethodGet,
		httpServer.URL+"/v1/aliyun/callback?state="+failingItem.State+"&error=access_denied&error_description=Denied", "", nil)
	if denied.StatusCode != http.StatusOK || !strings.Contains(readBody(t, denied), "Authorization failed") {
		t.Fatalf("failure page = %d", denied.StatusCode)
	}
	claimAfterFailure := do(t, client, http.MethodPost,
		httpServer.URL+"/v1/aliyun/sessions/"+failingSession.SessionID+"/claim", "",
		map[string]string{"X-Authorization-Session": failingSession.PollToken})
	if claimAfterFailure.StatusCode != http.StatusBadRequest || !strings.Contains(readBody(t, claimAfterFailure), "Denied") {
		t.Fatalf("claim after failure = %d", claimAfterFailure.StatusCode)
	}

	if missing := do(t, client, http.MethodGet, httpServer.URL+"/v1/aliyun/callback", "", nil); missing.StatusCode != http.StatusBadRequest {
		t.Fatalf("callback without state = %d", missing.StatusCode)
	}
	if noCode := do(t, client, http.MethodGet, httpServer.URL+"/v1/aliyun/callback?state=whatever", "", nil); noCode.StatusCode != http.StatusBadRequest {
		t.Fatalf("callback without code = %d", noCode.StatusCode)
	}
}

func TestRefreshEndpoint(t *testing.T) {
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	server, httpServer := newTestServer(t, config)
	client := httpServer.Client()
	target := httpServer.URL + "/v1/aliyun/token/refresh"
	proof := server.oauth.Proof("refresh-token")

	body, err := json.Marshal(map[string]any{"refresh_token": "refresh-token", "refresh_proof": proof})
	if err != nil {
		t.Fatal(err)
	}
	response := do(t, client, http.MethodPost, target, string(body), map[string]string{"Content-Type": "application/json"})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("refresh = %d: %s", response.StatusCode, readBody(t, response))
	}
	tokens := Tokens{}
	if err := json.Unmarshal([]byte(readBody(t, response)), &tokens); err != nil {
		t.Fatal(err)
	}
	if tokens.AccessToken != "access-token" || tokens.RefreshProof != proof || tokens.ExpiresIn != 7200 {
		t.Fatalf("refresh tokens = %+v", tokens)
	}

	wrongProof, err := json.Marshal(map[string]any{"refresh_token": "refresh-token", "refresh_proof": strings.Repeat("0", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if denied := do(t, client, http.MethodPost, target, string(wrongProof), map[string]string{"Content-Type": "application/json"}); denied.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong proof = %d", denied.StatusCode)
	}
	if short := do(t, client, http.MethodPost, target, `{"refresh_token":"refresh-token","refresh_proof":"short"}`, map[string]string{"Content-Type": "application/json"}); short.StatusCode != http.StatusBadRequest {
		t.Fatalf("short proof = %d", short.StatusCode)
	}
	if invalid := do(t, client, http.MethodPost, target, "not-json", map[string]string{"Content-Type": "application/json"}); invalid.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid body = %d", invalid.StatusCode)
	}
}

func TestPauseSwitchKeepsExistingSessionsDraining(t *testing.T) {
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	server, httpServer := newTestServer(t, config)
	client := httpServer.Client()

	create := do(t, client, http.MethodPost, httpServer.URL+"/v1/aliyun/sessions", "{}", nil)
	created := sessionCreateResponse{}
	if err := json.Unmarshal([]byte(readBody(t, create)), &created); err != nil {
		t.Fatal(err)
	}

	// Cut-over: stop issuing new sessions but let the ones already handed out drain.
	server.config.Server.PauseNewSessions = true
	paused := do(t, client, http.MethodPost, httpServer.URL+"/v1/aliyun/sessions", "{}", nil)
	if paused.StatusCode != http.StatusServiceUnavailable || !strings.Contains(readBody(t, paused), pausedMessage) {
		t.Fatalf("paused create = %d", paused.StatusCode)
	}

	statusURL := httpServer.URL + "/v1/aliyun/sessions/" + created.SessionID
	if status := do(t, client, http.MethodGet, statusURL, "", map[string]string{"X-Authorization-Session": created.PollToken}); status.StatusCode != http.StatusOK {
		t.Fatalf("status while paused = %d", status.StatusCode)
	}
	if claim := do(t, client, http.MethodPost, statusURL+"/claim", "", map[string]string{"X-Authorization-Session": created.PollToken}); claim.StatusCode != http.StatusOK {
		t.Fatalf("claim while paused = %d", claim.StatusCode)
	}
}

func TestPerIPLimitAndExpiry(t *testing.T) {
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	config.Server.MaxSessionsPerIP = 1
	server, httpServer := newTestServer(t, config)
	client := httpServer.Client()

	first := do(t, client, http.MethodPost, httpServer.URL+"/v1/aliyun/sessions", "{}", nil)
	if first.StatusCode != http.StatusCreated {
		t.Fatalf("first create = %d", first.StatusCode)
	}
	created := sessionCreateResponse{}
	if err := json.Unmarshal([]byte(readBody(t, first)), &created); err != nil {
		t.Fatal(err)
	}
	second := do(t, client, http.MethodPost, httpServer.URL+"/v1/aliyun/sessions", "{}", nil)
	if second.StatusCode != http.StatusTooManyRequests || !strings.Contains(readBody(t, second), "too many active authorization sessions") {
		t.Fatalf("second create = %d", second.StatusCode)
	}

	// Once the TTL passes, the session is gone even for its own poll token.
	server.Sessions().Clock = func() time.Time { return time.Now().Add(10 * time.Minute) }
	expired := do(t, client, http.MethodGet, httpServer.URL+"/v1/aliyun/sessions/"+created.SessionID, "",
		map[string]string{"X-Authorization-Session": created.PollToken})
	if expired.StatusCode != http.StatusNotFound {
		t.Fatalf("expired session = %d", expired.StatusCode)
	}
}

func TestSessionCreateFallsBackToCallbackFlowWhenQRFails(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusInternalServerError)
	}))
	defer broken.Close()
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	config.Aliyun.QRAuthorizeURL = broken.URL + "/oauth/authorize/qrcode"
	_, httpServer := newTestServer(t, config)
	client := httpServer.Client()

	create := do(t, client, http.MethodPost, httpServer.URL+"/v1/aliyun/sessions", "{}", nil)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("fallback create = %d: %s", create.StatusCode, readBody(t, create))
	}
	created := sessionCreateResponse{}
	if err := json.Unmarshal([]byte(readBody(t, create)), &created); err != nil {
		t.Fatal(err)
	}
	if created.Mode != "callback" || !strings.HasPrefix(created.AuthorizationURL, config.Aliyun.AuthorizeURL+"?") {
		t.Fatalf("fallback response = %+v", created)
	}
	if !strings.Contains(created.AuthorizationURL, "state=") || !strings.Contains(created.AuthorizationURL, "response_type=code") {
		t.Fatalf("callback URL = %s", created.AuthorizationURL)
	}
	if !strings.HasPrefix(created.QRCode, "data:image/png;base64,") {
		t.Fatal("the callback flow still has to render a QR code")
	}
}
