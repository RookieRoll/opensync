package engines

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"opensync/internal/storage"
)

func TestLocalBrowseNavigatesAroundProtectedDirectories(t *testing.T) {
	parent := storage.CanonicalPath(t.TempDir())
	protected := filepath.Join(parent, "application")
	selectable := filepath.Join(parent, "sync")
	for _, path := range []string{protected, selectable} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TAOSYNC_PROTECTED_DIRS", "")
	t.Chdir(protected)

	listing, err := LocalBrowse("")
	if err != nil {
		t.Fatal(err)
	}
	if listing["path"] != parent || listing["canSelect"] != false {
		t.Fatalf("default browse must open the parent for navigation: %v", listing)
	}
	directories := listing["directories"].([]map[string]any)
	if len(directories) != 1 || directories[0]["path"] != selectable {
		t.Fatalf("expected only the unprotected sibling: %v", directories)
	}
	if _, err := LocalBrowse(protected); err == nil || err.Error() != "local_path_protected" {
		t.Fatalf("protected directory browse must be denied, got %v", err)
	}
	listing, err = LocalBrowse(selectable)
	if err != nil || listing["canSelect"] != true {
		t.Fatalf("ordinary directory must be selectable: %v, %v", listing, err)
	}
}

// discoveryStore answers the engine row for an external OpenList instance.
type discoveryStore struct {
	row      map[string]any
	requests []string
	mutex    sync.Mutex
}

func (s *discoveryStore) QueryRows(query string, args ...any) ([]map[string]any, error) {
	if strings.Contains(query, "from openlist_list") {
		return []map[string]any{s.row}, nil
	}
	return nil, nil
}

func (s *discoveryStore) Exec(string, ...any) (int64, error)   { return 1, nil }
func (s *discoveryStore) Insert(string, ...any) (int64, error) { return 1, nil }

// discoveryPeer serves one small tree: a directory in the root, a directory
// inside it, and files whose names carry a space and a non-ASCII rune.
func discoveryPeer(t *testing.T, recorded *[]string, mutex *sync.Mutex) *httptest.Server {
	t.Helper()
	tree := map[string][]map[string]any{
		"/": {
			{"name": "photos", "is_dir": true},
			{"name": "readme.txt", "is_dir": false, "size": 12},
		},
		"/photos": {
			{"name": "2024", "is_dir": true},
			{"name": "cover.jpg", "is_dir": false, "size": 2048},
		},
		"/photos/2024": {
			{"name": "trip one.jpg", "is_dir": false, "size": 4096},
			{"name": "旅行.png", "is_dir": false, "size": 1024},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"code\":200,\"data\":{\"username\":\"tester\"}}"))
	})
	mux.HandleFunc("/api/fs/list", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mutex.Lock()
		*recorded = append(*recorded, body.Path)
		mutex.Unlock()
		children, known := tree[body.Path]
		if !known {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"code\":500,\"message\":\"not found\"}"))
			return
		}
		encoded, _ := json.Marshal(map[string]any{"code": 200,
			"data": map[string]any{"content": children, "total": len(children)}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(encoded)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// TestDirectoryDiscoveryWalksNestedDirectories proves a nested tree is listed
// level by level and that the joined paths are exactly what the engine receives.
func TestDirectoryDiscoveryWalksNestedDirectories(t *testing.T) {
	var recorded []string
	var mutex sync.Mutex
	server := discoveryPeer(t, &recorded, &mutex)

	store := &discoveryStore{row: map[string]any{
		"id": int64(7), "remark": "peer", "url": server.URL, "userName": "tester",
		"token": "t0ken", "engineType": "openlist", "systemKey": nil, "protected": int64(0),
		"createTime": int64(0), "copyConcurrency": int64(5),
	}}
	service := New(store, "app-secret")
	ctx := context.Background()

	names := func(path string) []string {
		entries, err := service.ChildPath(ctx, 7, path)
		if err != nil {
			t.Fatalf("list %q: %v", path, err)
		}
		out := make([]string, 0, len(entries))
		for _, entry := range entries {
			out = append(out, entry.Path)
		}
		return out
	}

	// Level 1: FilePathList is the picker's directory list, so files are dropped
	// and only the directory is reported.
	if got := names("/"); len(got) != 1 || got[0] != "photos" {
		t.Fatalf("root = %v", got)
	}

	// Level 2: the joined child path is what the engine is asked for.
	photos, err := storage.ChildPath("/", "photos")
	if err != nil || photos != "/photos" {
		t.Fatalf("ChildPath(/, photos) = %q, %v", photos, err)
	}
	if got := names(photos); len(got) != 1 || got[0] != "2024" {
		t.Fatalf("photos = %v", got)
	}

	// Level 3: a name with a space and a non-ASCII rune survives the join intact.
	year, err := storage.ChildPath(photos, "2024")
	if err != nil || year != "/photos/2024" {
		t.Fatalf("ChildPath(photos, 2024) = %q, %v", year, err)
	}
	if got := names(year); len(got) != 0 {
		t.Fatalf("2024 = %v, want no sub-directories", got)
	}
	for _, name := range []string{"trip one.jpg", "旅行.png"} {
		joined, err := storage.ChildPath(year, name)
		if err != nil {
			t.Fatalf("ChildPath(%q, %q): %v", year, name, err)
		}
		if want := "/photos/2024/" + name; joined != want {
			t.Errorf("ChildPath(%q, %q) = %q, want %q", year, name, joined, want)
		}
		if strings.Contains(joined, "%") {
			t.Errorf("a joined path must not percent-encode: %q", joined)
		}
	}

	// A trailing slash on the parent normalizes away before the request.
	if joined, err := storage.ChildPath("/photos/2024/", "cover.jpg"); err != nil ||
		joined != "/photos/2024/cover.jpg" {
		t.Fatalf("trailing slash join = %q, %v", joined, err)
	}
	if _, err := storage.ChildPath("/photos", ".."); err == nil {
		t.Fatal("a parent component must be rejected")
	}

	// The engine received exactly the three joined paths, each asked once.
	mutex.Lock()
	defer mutex.Unlock()
	want := []string{"/", "/photos", "/photos/2024"}
	if len(recorded) != len(want) {
		t.Fatalf("engine requests = %v, want %v", recorded, want)
	}
	for index, path := range want {
		if recorded[index] != path {
			t.Errorf("request %d path = %q, want %q", index, recorded[index], path)
		}
	}
}
