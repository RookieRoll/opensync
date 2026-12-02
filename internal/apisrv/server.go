// Package apisrv is the standalone public API service: the static update metadata,
// the anonymous sync statistics.
// Manifest bytes are read from <data>/release-metadata; nothing is registered here.
package apisrv

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"opensync/internal/statscounter"
)

const (
	contentSecurityPolicy = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'"
	permissionsPolicy     = "camera=(), microphone=(), geolocation=()"

	maxStatsBody          = 256
	jsonContentType       = "application/json; charset=utf-8"
)

// Server is the HTTP surface of cmd/opensync-api.
type Server struct {
	config   Config
	totals   *statscounter.Totals
	metadata *ReleaseMetadata
	logger   *slog.Logger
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
		totals:   totals,
		metadata: metadata,
		logger:   logger,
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
	mux.HandleFunc("GET /health", server.publicRoute(func(w http.ResponseWriter, r *http.Request) {
		server.writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "opensync-api"})
	}))
	server.handler = mux
	return server
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// publicRoute applies the frozen hardening headers of the authorization handlers.
func (s *Server) publicRoute(handler http.HandlerFunc) http.HandlerFunc {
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
