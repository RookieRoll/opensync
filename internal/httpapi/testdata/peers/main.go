// Command peers is a throwaway loopback peer for the /svr/alist connect test and
// the /svr/notify test send. It lives under testdata so the go tool never builds
// it as part of the module, and it is the "httptest substitute" used by the
// manual curl walkthrough in NOTES-w8.md.
package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
)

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
	openList := http.NewServeMux()
	openList.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"code\":200,\"data\":{\"username\":\"tester\"}}"))
	})
	openList.HandleFunc("/api/fs/list", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"code\":200,\"data\":{\"content\":[{\"name\":\"photos\",\"is_dir\":true}]}}"))
	})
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
	contents := fmt.Sprintf("openlist=%s\nnotify=%s\n", serve(openList), serve(receiver))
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
