package apisrv

import (
	"bytes"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"strings"

	"taosync/internal/apisession"
)

type healthResponse struct {
	Status  string `json:"status"`
	Service string `json:"service"`
}

// health answers the container probe.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, healthResponse{Status: "ok", Service: "taosync-auth"})
}

type sessionCreateResponse struct {
	SessionID        string `json:"session_id"`
	PollToken        string `json:"poll_token"`
	Status           string `json:"status"`
	AuthorizationURL string `json:"authorization_url"`
	QRCode           string `json:"qr_code"`
	ExpiresIn        int    `json:"expires_in"`
	PollInterval     int    `json:"poll_interval"`
	Mode             string `json:"mode"`
}

// sessionCreate opens one authorization session. While server.pause_new_sessions is on,
// new sessions are refused here only: callbacks, status polls and claims of the
// sessions already handed out keep draining on this instance.
func (s *Server) sessionCreate(w http.ResponseWriter, r *http.Request) {
	if s.config.Server.PauseNewSessions {
		s.writeError(w, http.StatusServiceUnavailable, pausedMessage)
		return
	}
	item, err := s.sessions.Create(s.clientIP(r))
	if err != nil {
		s.writeError(w, http.StatusTooManyRequests, err.Error())
		return
	}
	authorizationURL, mode, qrCode, err := s.startAuthorization(item)
	if err != nil {
		s.logger.Error("authorization session could not be created", "error", err)
		s.writeError(w, http.StatusInternalServerError, "authorization session could not be created")
		return
	}
	info := item.Info()
	s.writeJSON(w, http.StatusCreated, sessionCreateResponse{
		SessionID:        item.ID,
		PollToken:        item.PollToken,
		Status:           info.Status,
		AuthorizationURL: authorizationURL,
		QRCode:           qrCode,
		ExpiresIn:        remainingSeconds(info.ExpiresAt, s.now()),
		PollInterval:     pollIntervalSeconds,
		Mode:             mode,
	})
}

func (s *Server) startAuthorization(item *apisession.Session) (string, string, string, error) {
	authorizationURL := ""
	mode := "callback"
	if qrSession, err := s.oauth.CreateQRSession(); err == nil {
		authorizationURL = qrSession.AuthorizationURL
		item.SetProviderSID(qrSession.SID)
		mode = "qrcode"
	} else {
		s.logger.Warn("Aliyun QR endpoint unavailable, using callback flow", "error", err)
		authorizationURL = s.oauth.AuthorizationURL(item.State)
	}
	qrCode, err := qrDataURL(authorizationURL)
	if err != nil {
		return "", "", "", err
	}
	return authorizationURL, mode, qrCode, nil
}

type sessionStatusResponse struct {
	Status         string `json:"status"`
	ExpiresIn      int    `json:"expires_in"`
	Message        string `json:"message,omitempty"`
	ProviderStatus string `json:"provider_status,omitempty"`
}

// sessionStatus reports the state of one session and advances an open QR authorization.
func (s *Server) sessionStatus(w http.ResponseWriter, r *http.Request) {
	item, err := s.sessions.Get(r.PathValue("id"), r.Header.Get("X-Authorization-Session"))
	switch {
	case errors.Is(err, apisession.ErrForbidden):
		s.writeError(w, http.StatusForbidden, err.Error())
		return
	case errors.Is(err, apisession.ErrNotFound):
		s.writeError(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		s.writeError(w, http.StatusInternalServerError, "request failed")
		return
	}
	info := item.Info()
	if info.ProviderSID != "" && info.Status == "pending" {
		item.WithProviderLock(func() { s.advanceQRSession(item) })
		info = item.Info()
	}
	response := sessionStatusResponse{
		Status:         info.Status,
		ExpiresIn:      remainingSeconds(info.ExpiresAt, s.now()),
		Message:        info.Error,
		ProviderStatus: info.ProviderStatus,
	}
	s.writeJSON(w, http.StatusOK, response)
}

// advanceQRSession polls the upstream QR state and, once the scan succeeded, exchanges
// the returned code for tokens. Upstream failures stay invisible to the client.
func (s *Server) advanceQRSession(item *apisession.Session) {
	info := item.Info()
	if info.Status != "pending" || info.ProviderSID == "" {
		return
	}
	result, err := s.oauth.QRStatus(info.ProviderSID)
	if err != nil {
		s.logger.Warn("Aliyun QR status polling failed", "error", err)
		return
	}
	item.SetProviderStatus(result.Status)
	switch strings.ToLower(result.Status) {
	case "loginfailed", "failed", "expired", "canceled":
		item.FailPending("Aliyun authorization failed or expired")
		return
	}
	normalized := strings.ToLower(result.Status)
	if normalized != "loginsuccess" && normalized != "success" {
		return
	}
	if result.AuthCode == "" {
		return
	}
	tokens, err := s.oauth.ExchangeQRCode(result.AuthCode)
	if err != nil {
		s.logger.Warn("Aliyun QR status polling failed", "error", err)
		return
	}
	item.AuthorizeIfPending(tokens)
}

type claimResponse struct {
	Status       string `json:"status"`
	ClientID     string `json:"client_id"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
	RefreshProof string `json:"refresh_proof"`
}

type pendingResponse struct {
	Status string `json:"status"`
}

// sessionClaim hands the tokens to exactly one client; concurrent claims get 404.
func (s *Server) sessionClaim(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.sessions.Claim(r.PathValue("id"), r.Header.Get("X-Authorization-Session"))
	switch {
	case errors.Is(err, apisession.ErrForbidden):
		s.writeError(w, http.StatusForbidden, err.Error())
		return
	case errors.Is(err, apisession.ErrNotFound), errors.Is(err, apisession.ErrAlreadyClaimed):
		s.writeError(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if tokens == nil {
		s.writeJSON(w, http.StatusAccepted, pendingResponse{Status: "pending"})
		return
	}
	bundle, ok := tokens.(*Tokens)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, "request failed")
		return
	}
	s.writeJSON(w, http.StatusOK, claimResponse{
		Status:       "authorized",
		ClientID:     s.config.Aliyun.ClientID,
		AccessToken:  bundle.AccessToken,
		RefreshToken: bundle.RefreshToken,
		ExpiresIn:    bundle.ExpiresIn,
		TokenType:    bundle.TokenType,
		RefreshProof: bundle.RefreshProof,
	})
}

// callback finishes the browser flow and shows the frozen result page.
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	state := query.Get("state")
	if state == "" {
		s.writeError(w, http.StatusBadRequest, "state is required")
		return
	}
	if errorCode := query.Get("error"); errorCode != "" {
		message := query.Get("error_description")
		if message == "" {
			message = errorCode
		}
		if _, err := s.sessions.Fail(state, message); err != nil {
			s.writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.finishPage(w, false, message)
		return
	}
	code := query.Get("code")
	if code == "" {
		s.writeError(w, http.StatusBadRequest, "authorization code is required")
		return
	}
	tokens, err := s.oauth.ExchangeCode(code)
	if err != nil {
		s.logger.Warn("Aliyun authorization callback failed", "error", err)
		_, _ = s.sessions.Fail(state, "Aliyun authorization failed")
		s.finishPage(w, false, "Authorization failed. Return to TaoSync and try again.")
		return
	}
	if _, err := s.sessions.Complete(state, tokens); err != nil {
		if errors.Is(err, apisession.ErrStateNotFound) {
			s.writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.logger.Warn("Aliyun authorization callback failed", "error", err)
		_, _ = s.sessions.Fail(state, "Aliyun authorization failed")
		s.finishPage(w, false, "Authorization failed. Return to TaoSync and try again.")
		return
	}
	s.finishPage(w, true, "Authorization completed. You can return to TaoSync.")
}

func (s *Server) finishPage(w http.ResponseWriter, success bool, message string) {
	colour := "#c0362c"
	title := "Authorization failed"
	if success {
		colour = "#18864b"
		title = "Authorization completed"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := "<!doctype html><html><head><meta charset='utf-8'>" +
		"<meta name='viewport' content='width=device-width,initial-scale=1'>" +
		"<title>" + html.EscapeString(title) + "</title></head>" +
		"<body style='font-family:system-ui;padding:40px;color:#202124'>" +
		"<main style='max-width:520px;margin:auto'><h1 style='color:" + colour + "'>" +
		html.EscapeString(title) + "</h1><p>" + html.EscapeString(message) + "</p></main>" +
		"</body></html>"
	_, _ = io.WriteString(w, page)
}

// refresh exchanges a refresh token for the client that can prove it holds it.
func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	object, message := readJSONObject(r)
	if message != "" {
		s.writeError(w, http.StatusBadRequest, message)
		return
	}
	refreshToken := strings.TrimSpace(asString(object["refresh_token"]))
	refreshProof := strings.TrimSpace(asString(object["refresh_proof"]))
	if refreshToken == "" || len(refreshToken) > 8192 {
		s.writeError(w, http.StatusBadRequest, "refresh_token is required")
		return
	}
	if len(refreshProof) != 64 {
		s.writeError(w, http.StatusBadRequest, "refresh_proof is required")
		return
	}
	tokens, err := s.oauth.Refresh(refreshToken, refreshProof)
	switch {
	case errors.Is(err, ErrInvalidRefreshProof):
		s.writeError(w, http.StatusForbidden, err.Error())
		return
	case err != nil:
		s.logger.Warn("Aliyun token refresh failed", "error", err)
		s.writeError(w, http.StatusBadGateway, "Aliyun token refresh failed")
		return
	}
	s.writeJSON(w, http.StatusOK, tokens)
}

func readJSONObject(r *http.Request) (map[string]any, string) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, "invalid JSON body"
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, ""
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, "invalid JSON body"
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, "invalid JSON body"
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, "JSON body must be an object"
	}
	return object, ""
}
