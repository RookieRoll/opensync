package openlist

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// pageRequest is one /api/fs/list call the client made.
type pageRequest struct {
	Path    string
	Page    int
	PerPage int
	Refresh bool
}

// pagedPeer serves one directory of size entries, optionally reporting a total.
type pagedPeer struct {
	mutex     sync.Mutex
	requests  []pageRequest
	names     []string
	withTotal bool
}

func newPagedPeer(t *testing.T, count int, withTotal bool) (*pagedPeer, *httptest.Server) {
	t.Helper()
	peer := &pagedPeer{withTotal: withTotal}
	for index := 0; index < count; index++ {
		peer.names = append(peer.names, fmt.Sprintf("entry-%04d", index))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"code\":200,\"data\":{\"username\":\"tester\"}}"))
	})
	mux.HandleFunc("/api/fs/list", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Path    string `json:"path"`
			Page    int    `json:"page"`
			PerPage int    `json:"per_page"`
			Refresh bool   `json:"refresh"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		peer.mutex.Lock()
		peer.requests = append(peer.requests, pageRequest{
			Path: body.Path, Page: body.Page, PerPage: body.PerPage, Refresh: body.Refresh,
		})
		peer.mutex.Unlock()

		page := body.Page
		if page <= 0 {
			page = 1
		}
		start := (page - 1) * body.PerPage
		if start > len(peer.names) {
			start = len(peer.names)
		}
		end := start + body.PerPage
		if end > len(peer.names) {
			end = len(peer.names)
		}
		content := make([]map[string]any, 0, end-start)
		for _, name := range peer.names[start:end] {
			content = append(content, map[string]any{"name": name, "is_dir": false, "size": 1})
		}
		data := map[string]any{"content": content}
		if peer.withTotal {
			data["total"] = len(peer.names)
		}
		encoded, _ := json.Marshal(map[string]any{"code": 200, "data": data})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(encoded)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return peer, server
}

// listing walks one directory and reports what the client returned.
func listing(t *testing.T, server *httptest.Server) []string {
	t.Helper()
	client, err := New(context.Background(), server.URL, "token", 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	entries, err := client.directoryEntries(context.Background(), "/", 0, 0)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	return names
}

// checkPages asserts the request sequence honours the frozen page/per_page
// contract: pages climb from 1, every page asks for ListPageSize, the path is
// repeated, and only the first page may ask for a refresh.
func checkPages(t *testing.T, requests []pageRequest, wantPages int) {
	t.Helper()
	if len(requests) != wantPages {
		t.Fatalf("requests = %d, want %d: %+v", len(requests), wantPages, requests)
	}
	for index, request := range requests {
		if request.Page != index+1 {
			t.Errorf("request %d page = %d, want %d", index, request.Page, index+1)
		}
		if request.PerPage != ListPageSize {
			t.Errorf("request %d per_page = %d, want %d", index, request.PerPage, ListPageSize)
		}
		if request.Path != "/" {
			t.Errorf("request %d path = %q, want %q", index, request.Path, "/")
		}
		if index > 0 && request.Refresh {
			t.Errorf("request %d asked for a refresh; only page 1 may", index)
		}
	}
}

// TestDirectoryEntriesTakesEveryPageNotFullLastPage covers a listing whose last
// page is short: 450 children over 200-entry pages.
func TestDirectoryEntriesTakesEveryPageNotFullLastPage(t *testing.T) {
	peer, server := newPagedPeer(t, 450, true)
	names := listing(t, server)
	checkPages(t, peer.requests, 3)
	if len(names) != 450 {
		t.Fatalf("received %d names, want 450", len(names))
	}
	seen := map[string]bool{}
	for index, name := range names {
		if want := fmt.Sprintf("entry-%04d", index); name != want {
			t.Fatalf("name[%d] = %q, want %q", index, name, want)
		}
		if seen[name] {
			t.Fatalf("duplicate %q", name)
		}
		seen[name] = true
	}
}

// TestDirectoryEntriesStopsWhenExactlyDivisible covers 400 children over
// 200-entry pages: the total is reached on the second page, so no empty probe
// page may be requested.
func TestDirectoryEntriesStopsWhenExactlyDivisible(t *testing.T) {
	peer, server := newPagedPeer(t, 400, true)
	names := listing(t, server)
	checkPages(t, peer.requests, 2)
	if len(names) != 400 {
		t.Fatalf("received %d names, want 400", len(names))
	}
}

// TestDirectoryEntriesWithoutTotalPollsUntilEmptyPage covers a server that
// reports no total: only an empty page may end the walk.
func TestDirectoryEntriesWithoutTotalPollsUntilEmptyPage(t *testing.T) {
	peer, server := newPagedPeer(t, 450, false)
	names := listing(t, server)
	checkPages(t, peer.requests, 4)
	if len(names) != 450 {
		t.Fatalf("received %d names, want 450", len(names))
	}
}

// TestDirectoryEntriesRejectsAPartialListing proves a server that shrinks its
// total mid-walk is refused instead of yielding a short listing: a short listing
// would make a full sync delete files that were never seen.
func TestDirectoryEntriesRejectsAPartialListing(t *testing.T) {
	counted := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/me" {
			_, _ = w.Write([]byte("{\"code\":200,\"data\":{\"username\":\"tester\"}}"))
			return
		}
		counted++
		if counted == 1 {
			content := make([]map[string]any, 0, ListPageSize)
			for index := 0; index < ListPageSize; index++ {
				content = append(content, map[string]any{"name": fmt.Sprintf("a-%03d", index)})
			}
			encoded, _ := json.Marshal(map[string]any{"code": 200,
				"data": map[string]any{"content": content, "total": 500}})
			_, _ = w.Write(encoded)
			return
		}
		// The second page claims a different total.
		encoded, _ := json.Marshal(map[string]any{"code": 200,
			"data": map[string]any{"content": []map[string]any{}, "total": 300}})
		_, _ = w.Write(encoded)
	}))
	defer server.Close()

	client, err := New(context.Background(), server.URL, "token", 1)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if _, err := client.directoryEntries(context.Background(), "/", 0, 0); err == nil {
		t.Fatal("a partial listing must be refused")
	}
}
