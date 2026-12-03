package apisrv

import (
	_ "embed"
	"net/http"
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
