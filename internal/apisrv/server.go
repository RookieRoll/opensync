// Package apisrv is the standalone public API service: the static update metadata,
// the anonymous sync statistics and the Aliyun authorization flow used by the clients.
// Manifest bytes are read from <data>/release-metadata; nothing is registered here.
package apisrv

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"taosync/internal/apisession"
	"taosync/internal/statscounter"
)

const (
	contentSecurityPolicy = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'"
	permissionsPolicy     = "camera=(), microphone=(), geolocation=()"
	pausedMessage         = "authorization session creation is paused"
	maxStatsBody          = 256
	pollIntervalSeconds   = 2
	jsonContentType       = "application/json; charset=utf-8"
)

// Server is the HTTP surface of cmd/taosync-api.
type Server struct {
	config   Config
	oauth    *OAuthClient
	sessions *apisession.Store
	totals   *statscounter.Totals
	metadata *ReleaseMetadata
	logger   *slog.Logger
	now      func() time.Time
	handler  http.Handler
}

// New wires the route table. totals holds the anonymous counters of this process and
// metadata the published update manifests; a nil metadata serves no manifest channel.
func New(config Config, totals *statscounter.Totals, metadata *ReleaseMetadata, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	server := &Server{
		config:   config,
		oauth:    NewOAuthClient(config.Aliyun),
		sessions: apisession.New(config.Server.SessionTTL, config.Server.MaxSessionsPerIP),
		totals:   totals,
		metadata: metadata,
		logger:   logger,
		now:      time.Now,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", server.index)
	mux.HandleFunc("GET /index.html", server.index)
	mux.HandleFunc("GET /logo.ico", server.logo)
	mux.HandleFunc("GET /auth.json", server.manifest("stable"))
	mux.HandleFunc("GET /auth-dev.json", server.manifest("dev"))
	mux.HandleFunc("GET /latest.json", server.manifest("latest"))
	mux.HandleFunc("GET /v1/stats", server.statsGet)
	mux.HandleFunc("POST /v1/stats", server.statsPost)
	mux.HandleFunc("GET /health", server.oauthRoute(server.health))
	mux.HandleFunc("POST /v1/aliyun/sessions", server.oauthRoute(server.sessionCreate))
	mux.HandleFunc("GET /v1/aliyun/sessions/{id}", server.oauthRoute(server.sessionStatus))
	mux.HandleFunc("POST /v1/aliyun/sessions/{id}/claim", server.oauthRoute(server.sessionClaim))
	mux.HandleFunc("GET /v1/aliyun/callback", server.oauthRoute(server.callback))
	mux.HandleFunc("POST /v1/aliyun/token/refresh", server.oauthRoute(server.refresh))
	server.handler = mux
	return server
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// Sessions exposes the in-memory store (used by tests and health diagnostics).
func (s *Server) Sessions() *apisession.Store { return s.sessions }

// oauthRoute applies the frozen hardening headers of the authorization handlers.
func (s *Server) oauthRoute(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Cache-Control", "no-store")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Content-Security-Policy", contentSecurityPolicy)
		header.Set("Permissions-Policy", permissionsPolicy)
		handler(w, r)
	}
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, value any) {
	body, err := marshalJSON(value)
	if err != nil {
		http.Error(w, "request failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", jsonContentType)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeError mirrors the frozen JSON error shape {"code": ..., "message": ...}.
func (s *Server) writeError(w http.ResponseWriter, status int, message string) {
	s.writeJSON(w, status, map[string]any{"code": status, "message": message})
}

func marshalJSON(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}

// clientIP resolves the requesting address, honouring the proxy headers only when the
// deployment explicitly trusts them (server.trust_proxy_headers).
func (s *Server) clientIP(r *http.Request) string {
	if s.config.Server.TrustProxyHeaders {
		if realIP := strings.TrimSpace(r.Header.Get("X-Real-Ip")); realIP != "" {
			return realIP
		}
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			parts := strings.Split(forwarded, ",")
			if address := strings.TrimSpace(parts[len(parts)-1]); address != "" {
				return address
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		if r.RemoteAddr == "" {
			return "unknown"
		}
		return r.RemoteAddr
	}
	return host
}

// readLimitedBody reads up to limit bytes and reports whether the body was truncated.
func readLimitedBody(r *http.Request, limit int64) ([]byte, bool, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(body)) > limit {
		return body, true, nil
	}
	return body, false, nil
}

// checkDeclaredLength validates a Content-Length header against the frozen limits and
// returns the HTTP status a caller must reply with when it is unusable.
func checkDeclaredLength(r *http.Request, limit int64) (int, bool) {
	raw := r.Header.Get("Content-Length")
	if raw == "" {
		return 0, false
	}
	length, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || length < 0 {
		return http.StatusBadRequest, true
	}
	if length > limit {
		return http.StatusRequestEntityTooLarge, true
	}
	return 0, false
}

func contentTypeIsJSON(r *http.Request) bool {
	base := strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]
	return strings.EqualFold(strings.TrimSpace(base), "application/json")
}

func remainingSeconds(deadline time.Time, now time.Time) int {
	seconds := int(deadline.Sub(now).Seconds())
	if seconds < 0 {
		return 0
	}
	return seconds
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
