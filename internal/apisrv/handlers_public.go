package apisrv

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
)

//go:embed static/logo.ico
var logoICO []byte

// landingPage is the minimal static page of this origin: it explains what the host is
// and links the three published manifests. It carries no registry listing of its own.
const landingPage = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <meta name="color-scheme" content="light dark">
  <title>opensync · 更新元数据</title>
  <style>
    :root { color-scheme:light dark; --bg:#fbfcfb; --ink:#192822; --muted:#52645d; --accent:#006749; }
    @media(prefers-color-scheme:dark){ :root { --bg:#171c19; --ink:#edf3ed; --muted:#aec1b5; --accent:#86ddaf; } }
    body{margin:0;background:var(--bg);color:var(--ink);font:16px/1.55 system-ui,sans-serif}
    main{max-width:640px;margin:auto;padding:48px 20px}
    h1{font:700 22px/1.2 Georgia,serif;border-top:4px solid var(--accent);padding-top:16px}
    p{color:var(--muted)} a{color:var(--accent)}
  </style>
</head>
<body>
<main>
  <h1>opensync · 更新元数据</h1>
  <p>本服务只发布 opensync 客户端校验更新包所需的静态元数据。</p>
  <ul>
    <li><a href="./latest.json">latest.json</a>（最新正式版与下载目录）</li>
    <li><a href="./auth.json">auth.json</a>（正式版）</li>
    <li><a href="./auth-dev.json">auth-dev.json</a>（开发版）</li>
  </ul>
</main>
</body>
</html>
`

// index serves the static landing page above.
func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(landingPage))
}

// logo keeps the icon URL that the published pages already reference.
func (s *Server) logo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/x-icon")
	_, _ = w.Write(logoICO)
}

// manifest serves one published channel. A channel without a published document is
// already replaced by the frozen empty manifest at start-up, so only an unconfigured
// server (nil metadata, tests only) can fail here.
func (s *Server) manifest(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var raw []byte
		var err error
		if s.metadata == nil {
			err = errNoMetadata
		} else {
			raw, err = s.metadata.Channel(kind)
		}
		if err != nil {
			s.logger.Error("release metadata unavailable", "kind", kind, "error", err)
			http.Error(w, "request failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", jsonContentType)
		_, _ = w.Write(raw)
	}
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
