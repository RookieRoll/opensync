package httpapi

import (
	"net/http"
	"strings"
)

// serveStatic reproduces the two frozen catch-all handlers:
//
//	MainIndex        matches "/" and "/index.html" and always renders index.html
//	                 with Cache-Control: no-store
//	StaticFileHandler serves the built frontend from the embedded directory
//
// One deliberate difference (v0.2 requirement): a missing static asset returns
// 404 instead of silently rendering index.html. A Tornado StaticFileHandler
// answers 404 for a missing file too, so only unknown SPA routes fall back.
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	if s.static == nil {
		http.NotFound(w, r)
		return
	}
	path := r.URL.Path
	if path == "" || path == "/" || path == "/index.html" {
		s.writeIndex(w, r)
		return
	}
	if strings.HasPrefix(path, "/svr/") {
		// No frozen route matched: answer like Torando's 404 rather than the SPA.
		http.NotFound(w, r)
		return
	}
	if served := s.serveAsset(w, r, path); served {
		return
	}
	if isAssetRequest(path) {
		// A missing static file is a 404; it must never be answered with index.html
		// (v0.2 requirement, and Tornado's StaticFileHandler behaves the same).
		http.NotFound(w, r)
		return
	}
	// Unknown SPA route (hash routing means most pages never reach the server).
	s.writeIndex(w, r)
}

func (s *Server) writeIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	s.static.ServeHTTP(w, withPath(r, "/index.html"))
}

// serveAsset tries to serve a real file from the embedded frontend.
func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, path string) bool {
	recorder := &recordingWriter{header: http.Header{}}
	s.static.ServeHTTP(recorder, withPath(r, path))
	if recorder.status == http.StatusNotFound {
		return false
	}
	for key, values := range recorder.header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	if s.isHashedAsset(path) {
		// Vite emits content-hashed file names, so they can be cached forever.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	w.WriteHeader(recorder.status)
	_, _ = w.Write(recorder.body)
	return true
}

// isAssetRequest reports whether a path names a static file rather than an SPA
// route: anything under /assets/ or with a file extension.
func isAssetRequest(path string) bool {
	if strings.HasPrefix(path, "/assets/") {
		return true
	}
	last := path[strings.LastIndex(path, "/")+1:]
	return strings.Contains(last, ".")
}

// isHashedAsset matches Vite's content-hashed output names (name-<8+ chars>.ext).
func (s *Server) isHashedAsset(path string) bool {
	slash := strings.LastIndex(path, "/")
	name := path[slash+1:]
	dot := strings.LastIndex(name, ".")
	if dot <= 0 {
		return false
	}
	base := name[:dot]
	dash := strings.LastIndex(base, "-")
	if dash <= 0 {
		return false
	}
	hash := base[dash+1:]
	if len(hash) < 8 {
		return false
	}
	for _, ch := range hash {
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
}

func withPath(r *http.Request, path string) *http.Request {
	clone := r.Clone(r.Context())
	clone.URL.Path = path
	clone.URL.RawPath = ""
	return clone
}

// recordingWriter captures an embedded-filesystem response so the caller can
// decide whether to keep it (asset) or replace it (SPA fallback).
type recordingWriter struct {
	header http.Header
	body   []byte
	status int
}

func (w *recordingWriter) Header() http.Header { return w.header }

func (w *recordingWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *recordingWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.body = append(w.body, data...)
	return len(data), nil
}

