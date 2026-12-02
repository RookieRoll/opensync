package sync

import (
	"path/filepath"
	"testing"

	"opensync/internal/repository"
)

// TestSQLCacheStore covers the listing cache on the real frozen tables, including
// the mount lifetime a listing expires against.
func TestSQLCacheStore(t *testing.T) {
	store, err := repository.Open(filepath.Join(t.TempDir(), "taoSync.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := repository.Migrate(store.DB(), "", "", func(value string) (string, error) {
		return "hashed:" + value, nil
	}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	mountID, err := store.Insert("insert into storage_mount(engineId, name, driverType, config) values(1, 'photos', 'local', '{}')")
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	cache := NewSQLCacheStore(store)
	size := int64(5)
	row := CacheRow{MountID: mountID, Path: "/photos", Strict: true, SourceReady: true,
		Entries: []CacheEntry{{Name: "a.jpg", Size: &size}}}
	if err := cache.Save(row); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, ok, err := cache.Load(mountID, "/photos")
	if err != nil || !ok || len(loaded.Entries) != 1 || loaded.Entries[0].Name != "a.jpg" {
		t.Fatalf("load = %+v (%v)", loaded, err)
	}
	days, epoch, ok, err := cache.MountCache(mountID)
	if err != nil || !ok || days != 30 || epoch != 1 {
		t.Fatalf("mount cache = %v %v %v (%v)", days, epoch, ok, err)
	}
	if err := cache.Save(CacheRow{MountID: mountID, Path: "/photos/2024"}); err != nil {
		t.Fatalf("save child: %v", err)
	}
	if err := cache.Forget(mountID, "/photos"); err != nil {
		t.Fatalf("forget: %v", err)
	}
	if _, ok, _ := cache.Load(mountID, "/photos/2024"); ok {
		t.Fatal("forget must drop the subtree")
	}
	if err := cache.ForgetMount(mountID); err != nil {
		t.Fatalf("forget mount: %v", err)
	}
}
