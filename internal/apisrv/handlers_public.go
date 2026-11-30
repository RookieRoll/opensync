package apisrv

import (
	"bytes"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"taosync/internal/trustmanifest"
)

//go:embed static/index.html
var indexHTML []byte

//go:embed static/logo.ico
var logoICO []byte

// trustIndex serves the manifest landing page (identical bytes to the frozen one).
func (s *Server) trustIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(indexHTML)
}

// logo serves the icon referenced by the landing page.
func (s *Server) logo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/x-icon")
	_, _ = w.Write(logoICO)
}

// manifest renders one channel of the trust registry.
func (s *Server) manifest(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := Snapshot(s.config.TrustDatabase, nil, kind, nil)
		if err != nil {
			s.logger.Error("manifest snapshot failed", "kind", kind, "error", err)
			http.Error(w, "request failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", jsonContentType)
		_, _ = w.Write(raw)
	}
}

// trustPush accepts one release manifest from the publisher. An unconfigured key
// disables writes entirely, and every rejection happens before the registry is opened.
func (s *Server) trustPush(w http.ResponseWriter, r *http.Request) {
	expected := s.config.Trust.APIKey
	supplied := r.Header.Get("Authorization")
	if expected == "" || subtle.ConstantTimeCompare([]byte(supplied), []byte("Bearer "+expected)) != 1 {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if !contentTypeIsJSON(r) {
		http.Error(w, http.StatusText(http.StatusUnsupportedMediaType), http.StatusUnsupportedMediaType)
		return
	}
	if status, failed := checkDeclaredLength(r, trustmanifest.MaxManifestBytes); failed {
		http.Error(w, http.StatusText(status), status)
		return
	}
	body, truncated, err := readLimitedBody(r, trustmanifest.MaxManifestBytes)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if truncated {
		http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
		return
	}
	if _, err := Snapshot(s.config.TrustDatabase, body, "stable", nil); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// statsGet reports the anonymous totals accumulated by this process.
func (s *Server) statsGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	files, bytes := s.totals.Snapshot()
	body, err := marshalJSON(struct {
		Files string `json:"files"`
		Bytes string `json:"bytes"`
	}{Files: files.String(), Bytes: bytes.String()})
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	_, _ = w.Write(body)
}

// statsPost accumulates one anonymous report. Invalid reports never move the totals.
func (s *Server) statsPost(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if !contentTypeIsJSON(r) {
		http.Error(w, http.StatusText(http.StatusUnsupportedMediaType), http.StatusUnsupportedMediaType)
		return
	}
	if status, failed := checkDeclaredLength(r, maxStatsBody); failed {
		http.Error(w, http.StatusText(status), status)
		return
	}
	body, truncated, err := readLimitedBody(r, maxStatsBody)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if truncated {
		http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
		return
	}
	files, bytes, ok := parseStatsReport(body)
	if !ok {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	s.totals.Add(files, bytes)
	w.WriteHeader(http.StatusNoContent)
}

// parseStatsReport enforces exactly two integer fields in the signed 64-bit range and
// rejects a byte count without files, so the totals cannot be inflated by a broken client.
func parseStatsReport(raw []byte) (int64, int64, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return 0, 0, false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return 0, 0, false
	}
	object, ok := value.(map[string]any)
	if !ok || len(object) != 2 {
		return 0, 0, false
	}
	files, ok := statsInteger(object["files"])
	if !ok {
		return 0, 0, false
	}
	bytes, ok := statsInteger(object["bytes"])
	if !ok {
		return 0, 0, false
	}
	if files == 0 && bytes != 0 {
		return 0, 0, false
	}
	return files, bytes, true
}

func statsInteger(value any) (int64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	parsed, err := strconv.ParseInt(number.String(), 10, 64)
	if err != nil || parsed < 0 {
		return 0, false
	}
	return parsed, true
}
