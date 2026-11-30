// Package webfs embeds the built frontend so the Go binary is self-contained and
// builds even before web/dist exists.
//
// Build-time contract: the release build copies web/dist/* into internal/webfs/dist
// before "go build". The placeholder index.html committed here keeps
// "go build ./..." working in a checkout without a frontend build.
package webfs

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed dist
var embedded embed.FS

// Dist returns the embedded frontend root.
func Dist() fs.FS {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}

// Handler serves the embedded frontend for one request path.
//
// It mirrors Tornado's StaticFileHandler for the built files: a directory request
// serves index.html, /index.html is rendered by the caller, and a missing file is
// a 404 (the SPA fallback happens in the HTTP layer, never here).
func Handler() http.Handler {
	fileServer := http.FileServer(http.FS(Dist()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" || path == "index.html" {
			serveBytes(w, r, "index.html", "text/html; charset=UTF-8")
			return
		}
		info, err := fs.Stat(Dist(), path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if info.IsDir() {
			serveBytes(w, r, path+"/index.html", "text/html; charset=UTF-8")
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

func serveBytes(w http.ResponseWriter, r *http.Request, name, contentType string) {
	data, err := fs.ReadFile(Dist(), name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(data)
}
