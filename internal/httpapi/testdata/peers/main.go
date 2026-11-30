// Command peers is a throwaway loopback peer for the W8 HTTP surface: the
// /svr/alist connect test, POST action=mkdir, the folder picker and the notify
// test send. It lives under testdata so the go tool never builds it with the
// module; it is the substitute used by the manual curl walkthrough in
// NOTES-w8.md, and its /api/fs/list honours the frozen page/per_page contract so
// a paginated listing can be exercised by hand too.
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
)

// defaultPerPage is AList's per_page for a client that sends none.
const defaultPerPage = 200

// tree is the synthetic filesystem: virtual directory -> ordered children.
func tree() map[string][]map[string]any {
	root := make([]map[string]any, 0, 450)
	root = append(root,
		map[string]any{"name": "photos", "is_dir": true},
		map[string]any{"name": "docs", "is_dir": true},
		map[string]any{"name": "readme.txt", "is_dir": false, "size": 12},
	)
	// 447 filler entries give "/" 450 children: three pages of 200/200/50.
	for index := 0; index < 447; index++ {
		root = append(root, map[string]any{
			"name": fmt.Sprintf("file-%03d.bin", index), "is_dir": false, "size": index,
		})
	}
	return map[string][]map[string]any{
		"/": root,
		"/photos": {
			{"name": "2024", "is_dir": true},
			{"name": "cover.jpg", "is_dir": false, "size": 2048},
		},
		"/photos/2024": {
			{"name": "trip one.jpg", "is_dir": false, "size": 4096},
			{"name": "旅行.png", "is_dir": false, "size": 1024},
		},
		"/docs": {
			{"name": "manual.pdf", "is_dir": false, "size": 999},
		},
	}
}

// listPage is one /api/fs/list request body.
type listPage struct {
	Path    string `json:"path"`
	Page    int    `json:"page"`
	PerPage int    `json:"per_page"`
	Refresh bool   `json:"refresh"`
}

// serveList answers one listing page with the frozen envelope and a total.
func serveList(files map[string][]map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request listPage
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			_, _ = w.Write([]byte("{\"code\":400,\"message\":\"bad request\"}"))
			return
		}
		fmt.Printf("openlist peer: list path=%s page=%d per_page=%d refresh=%t\n",
			request.Path, request.Page, request.PerPage, request.Refresh)
		children, known := files[normalize(request.Path)]
		if !known {
			_, _ = w.Write([]byte("{\"code\":500,\"message\":\"not found\"}"))
			return
		}
		perPage := request.PerPage
		if perPage <= 0 {
			perPage = defaultPerPage
		}
		page := request.Page
		if page <= 0 {
			page = 1
		}
		start := (page - 1) * perPage
		if start > len(children) {
			start = len(children)
		}
		end := start + perPage
		if end > len(children) {
			end = len(children)
		}
		body, _ := json.Marshal(map[string]any{
			"code": 200,
			"data": map[string]any{"content": children[start:end], "total": len(children)},
		})
		_, _ = w.Write(body)
	}
}

// normalize mirrors the client: one leading slash, no trailing slash, "/" stays.
func normalize(value string) string {
	if value == "" {
		return "/"
	}
	trimmed := value
	for len(trimmed) > 1 && trimmed[len(trimmed)-1] == '/' {
		trimmed = trimmed[:len(trimmed)-1]
	}
	if trimmed[0] != '/' {
		trimmed = "/" + trimmed
	}
	return trimmed
}

func serve(handler http.Handler) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	go func() { _ = http.Serve(listener, handler) }()
	return "http://" + listener.Addr().String()
}

func main() {
	files := tree()
	openList := http.NewServeMux()
	openList.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"code\":200,\"data\":{\"username\":\"tester\"}}"))
	})
	openList.HandleFunc("/api/fs/list", serveList(files))
	openList.HandleFunc("/api/fs/mkdir", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = w.Write([]byte("{\"code\":405}"))
			return
		}
		fmt.Printf("openlist peer: mkdir body=%s\n", readBody(r))
		_, _ = w.Write([]byte("{\"code\":200,\"data\":{}}"))
	})
	openList.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"code\":200,\"data\":{}}"))
	})

	receiver := http.NewServeMux()
	receiver.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Printf("notify peer: %s %s body=%s\n", r.Method, r.URL.Path, readBody(r))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"code\":200,\"msg\":\"ok\"}"))
	})

	out := os.Args[1]
	contents := "openlist=" + serve(openList) + "\nnotify=" + serve(receiver) + "\n"
	if err := os.WriteFile(out, []byte(contents), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	select {}
}

func readBody(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	buffer := make([]byte, 4096)
	read, _ := r.Body.Read(buffer)
	return string(buffer[:read])
}

var _ = strconv.Itoa
