package engines

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// authSession is one in-flight Aliyun scan authorization.
type authSession struct {
	engineID int64
	server   string
	id       string
	pollKey  string
	expires  time.Time
	mutex    sync.Mutex
}

var authSessions = struct {
	mutex sync.Mutex
	items map[string]*authSession
}{items: map[string]*authSession{}}

// AliyunAuthStart is aliyunAuth.start: open a scan session with the configured
// authorization service and hand the client a handle it can poll.
func (s *Service) AliyunAuthStart(ctx context.Context, engineID int64) (map[string]any, error) {
	if _, err := s.requireTaoSync(engineID); err != nil {
		return nil, err
	}
	s.cleanupSessions()
	server := s.authServerURL()
	if server == "" {
		return nil, fail("Aliyun authorization service is not configured")
	}
	if err := secureAuthServer(server); err != nil {
		return nil, err
	}
	data, err := s.remoteRequest(ctx, http.MethodPost, server+"/v1/aliyun/sessions", nil, map[string]any{})
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"session_id", "poll_token", "qr_code"} {
		if textOf(data[key]) == "" {
			return nil, fail("Aliyun authorization service returned an incomplete session")
		}
	}
	expiresIn := clampSeconds(data["expires_in"], 300, 30, 1800)
	handle, err := randomHandle()
	if err != nil {
		return nil, err
	}
	authSessions.mutex.Lock()
	authSessions.items[handle] = &authSession{
		engineID: engineID,
		server:   server,
		id:       textOf(data["session_id"]),
		pollKey:  textOf(data["poll_token"]),
		expires:  time.Now().Add(time.Duration(expiresIn) * time.Second),
	}
	authSessions.mutex.Unlock()
	return map[string]any{
		"handle":           handle,
		"status":           "pending",
		"qrCode":           data["qr_code"],
		"authorizationUrl": textOf(data["authorization_url"]),
		"expiresIn":        expiresIn,
		"pollInterval":     clampSeconds(data["poll_interval"], 2, 1, 10),
	}, nil
}

// AliyunAuthPoll is aliyunAuth.poll: one state check, and the claim call that
// turns an authorized session into stored credentials.
func (s *Service) AliyunAuthPoll(ctx context.Context, engineID int64, handle string) (map[string]any, error) {
	s.cleanupSessions()
	authSessions.mutex.Lock()
	session := authSessions.items[handle]
	authSessions.mutex.Unlock()
	if session == nil || session.engineID != engineID {
		return nil, fail("Aliyun authorization session not found or expired")
	}
	session.mutex.Lock()
	defer session.mutex.Unlock()
	header := http.Header{"X-Authorization-Session": []string{session.pollKey}}
	sessionURL := session.server + "/v1/aliyun/sessions/" + session.id
	status, err := s.remoteRequest(ctx, http.MethodGet, sessionURL, header, nil)
	if err != nil {
		return nil, err
	}
	state := textOf(status["status"])
	if state == "" {
		state = "pending"
	}
	switch state {
	case "pending":
		return map[string]any{"status": state, "expiresIn": intOf(status["expires_in"])}, nil
	case "error":
		s.dropSession(handle)
		message := textOf(status["message"])
		if message == "" {
			message = "Aliyun authorization failed"
		}
		return nil, &Error{Key: message}
	case "authorized":
	default:
		return nil, fail("unknown Aliyun authorization status")
	}
	tokens, err := s.remoteRequest(ctx, http.MethodPost, sessionURL+"/claim", header, map[string]any{})
	if err != nil {
		return nil, err
	}
	refreshToken := strings.TrimSpace(textOf(tokens["refresh_token"]))
	refreshProof := strings.TrimSpace(textOf(tokens["refresh_proof"]))
	accessToken := strings.TrimSpace(textOf(tokens["access_token"]))
	if refreshToken == "" || refreshProof == "" || accessToken == "" {
		return nil, fail("Aliyun authorization service returned incomplete tokens")
	}
	s.dropSession(handle)
	expiresAt := time.Now().Add(time.Duration(clampSeconds(tokens["expires_in"], 7200, 60, 7*24*3600)) * time.Second)
	return map[string]any{
		"status": "authorized",
		"config": map[string]any{
			"auth_mode":        "service",
			"auth_service_url": session.server,
			"client_id":        textOf(tokens["client_id"]),
			"client_secret":    "",
			"refresh_token":    refreshToken,
			"refresh_proof":    refreshProof,
			"access_token":     accessToken,
			"expires_at":       expiresAt.Unix(),
		},
	}, nil
}

// remoteRequest is aliyunAuth._remote_request: 15s connect / 45s overall, JSON
// bodies, and an error naming the service on any 4xx/5xx.
func (s *Service) remoteRequest(ctx context.Context, method, endpoint string, header http.Header, body any) (map[string]any, error) {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, payload)
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, values := range header {
		request.Header[http.CanonicalHeaderKey(key)] = values
	}
	response, err := s.httpClient().Do(request)
	if err != nil {
		return nil, &Error{Key: "Aliyun authorization service failed: " + err.Error()}
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		data = map[string]any{}
	}
	if response.StatusCode >= 400 {
		message := firstNonEmpty(textOf(data["message"]), textOf(data["msg"]), textOf(data["error"]))
		if message == "" {
			message = fmt.Sprintf("HTTP %d", response.StatusCode)
		}
		return nil, &Error{Key: "Aliyun authorization service failed: " + message}
	}
	return data, nil
}

func (s *Service) dropSession(handle string) {
	authSessions.mutex.Lock()
	delete(authSessions.items, handle)
	authSessions.mutex.Unlock()
}

func (s *Service) cleanupSessions() {
	now := time.Now()
	authSessions.mutex.Lock()
	for handle, session := range authSessions.items {
		if !session.expires.After(now) {
			delete(authSessions.items, handle)
		}
	}
	authSessions.mutex.Unlock()
}

func (s *Service) httpClient() *http.Client {
	if s.client != nil {
		return s.client
	}
	return &http.Client{Timeout: 45 * time.Second}
}

// SetClient replaces the HTTP client used for the Aliyun authorization service.
func (s *Service) SetClient(client *http.Client) {
	if client != nil {
		s.client = client
	}
}

// clampSeconds mirrors "max(low, min(int(value or fallback), high))".
func clampSeconds(value any, fallback, low, high int64) int64 {
	seconds, ok := intValue(value)
	if !ok || seconds == 0 {
		seconds = fallback
	}
	if seconds < low {
		return low
	}
	if seconds > high {
		return high
	}
	return seconds
}

func randomHandle() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
