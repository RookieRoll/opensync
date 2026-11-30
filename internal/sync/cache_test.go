package sync

import (
	"testing"
	"time"
)

func testCache(t *testing.T) (*DirectoryCache, *MemoryCacheStore) {
	t.Helper()
	store := NewMemoryCacheStore()
	store.SetMountCache(1, 30, 1)
	cache := NewDirectoryCache(store)
	cache.clock = func() time.Time { return time.Unix(1_700_000_000, 0) }
	return cache, store
}

// TestDirectoryCacheHitAndExpiry covers the frozen read rules: a row is served
// while it is young enough, a strict read refuses a lenient row, and an expired
// row is dropped instead of served.
func TestDirectoryCacheHitAndExpiry(t *testing.T) {
	cache, _ := testCache(t)
	size := int64(3)
	token := cache.Scan(1, "/docs")
	cache.Record(token, []Entry{{Path: "a.txt", Size: &size}}, false, nil)
	cache.Close(token)
	if entries, ok := cache.Read(1, "/docs", false, false); !ok || len(entries) != 1 {
		t.Fatalf("expected a cache hit, got %v %v", entries, ok)
	}
	if _, ok := cache.Read(1, "/docs", true, false); ok {
		t.Fatal("a strict read must refuse a lenient row")
	}
	token = cache.Scan(1, "/docs")
	cache.Record(token, []Entry{{Path: "a.txt", Size: &size}}, true, nil)
	cache.Close(token)
	if _, ok := cache.Read(1, "/docs", true, true); !ok {
		t.Fatal("a strict, source-ready row must be readable")
	}
	cache.clock = func() time.Time { return time.Unix(1_700_000_000, 0).Add(31 * 24 * time.Hour) }
	if _, ok := cache.Read(1, "/docs", false, false); ok {
		t.Fatal("an expired row must be dropped")
	}
	store := NewMemoryCacheStore()
	store.SetMountCache(1, 0, 1)
	disabled := NewDirectoryCache(store)
	disabled.Record(disabled.Scan(1, "/docs"), []Entry{{Path: "a.txt"}}, true, nil)
	if _, ok := disabled.Read(1, "/docs", false, false); ok {
		t.Fatal("cacheDays 0 must disable the cache")
	}
}

// TestDirectoryCacheChangePatchesParent mirrors directoryCache.change: the parent
// listing is patched in place and the changed subtree is forgotten.
func TestDirectoryCacheChangePatchesParent(t *testing.T) {
	cache, _ := testCache(t)
	size := int64(1)
	token := cache.Scan(1, "/")
	cache.Record(token, []Entry{{Path: "keep.txt", Size: &size}}, true, nil)
	cache.Close(token)
	cache.Change(1, "/new.txt", "file", number(9))
	entries, ok := cache.Read(1, "/", false, false)
	if !ok {
		t.Fatal("the parent listing must stay readable")
	}
	if len(entries) != 2 || entries[0].Path != "keep.txt" || entries[1].Path != "new.txt" || entries[1].SizeOrZero() != 9 {
		t.Fatalf("patched listing = %v", entries)
	}
	cache.Change(1, "/new.txt", "delete", nil)
	entries, _ = cache.Read(1, "/", false, false)
	if len(entries) != 1 {
		t.Fatalf("deleted entry must be removed, got %v", entries)
	}
	cache.Change(1, "/a/b", "directory", nil)
	root, ok := cache.Read(1, "/", false, false)
	if !ok || len(root) != 2 || root[0].Path != "a" || !root[0].IsDir {
		t.Fatalf("a directory change must appear in the root listing: %v", root)
	}
	stale := cache.Scan(1, "/docs")
	cache.Change(1, "/docs/x.txt", "file", number(2))
	cache.Record(stale, []Entry{{Path: "outdated.txt"}}, true, nil)
	cache.Close(stale)
	if entries, ok := cache.Read(1, "/docs", false, false); ok && len(entries) == 1 && entries[0].Path == "outdated.txt" {
		t.Fatal("a listing invalidated during the scan must not be stored")
	}
}

// TestDirectoryCacheAliasMapsSiblingMount follows cloudAliasPath: a folder id seen
// on one mount names the same directory on a sibling mount of the same drive.
func TestDirectoryCacheAliasMapsSiblingMount(t *testing.T) {
	cache, _ := testCache(t)
	token := cache.Scan(1, "/photos")
	cache.Record(token, nil, true, &CacheFolder{Cloud: "aliyun", FolderID: "f-42"})
	cache.Close(token)
	if mapped := cache.AliasPath(1, "/photos/2024/a.jpg", 2, "f-42", ""); mapped != "/2024/a.jpg" {
		t.Fatalf("alias = %q", mapped)
	}
	if mapped := cache.AliasPath(1, "/unknown/file.jpg", 2, "", ""); mapped != "/" {
		t.Fatalf("an unknown mapping must stay at the root, got %q", mapped)
	}
}
