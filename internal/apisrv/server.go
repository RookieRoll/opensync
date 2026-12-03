// Package apisrv serves the static update metadata.
// Manifest bytes are read from <data>/release-metadata; nothing is registered here.
package apisrv

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
)

const (
	contentSecurityPolicy = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'"
	permissionsPolicy     = "camera=(), microphone=(), geolocation=()"

	jsonContentType = "application/json; charset=utf-8"
)

// Server is the HTTP surface of cmd/opensync-api.
type Server struct {
	metadata *ReleaseMetadata
	logger   *slog.Logger
	handler  http.Handler
}

// New serves the published update manifests.
func New(metadata *ReleaseMetadata, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	server := &Server{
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

func marshalJSON(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}
