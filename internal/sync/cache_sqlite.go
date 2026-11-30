package sync

import (
	"encoding/json"
	"time"

	"taosync/internal/repository"
)

// SQLCacheStore implements CacheStore on the frozen storage_directory_cache and
// storage_mount tables. Every method is one short statement: a listing is written
// or dropped outside any transaction, and the run never holds a write lock while a
// transfer is in flight.
type SQLCacheStore struct {
	store *repository.Store
}

// NewSQLCacheStore binds the directory cache to the application database.
func NewSQLCacheStore(store *repository.Store) *SQLCacheStore {
	return &SQLCacheStore{store: store}
}

// Load implements CacheStore.
func (s *SQLCacheStore) Load(mountID int64, path string) (CacheRow, bool, error) {
	rows, err := s.store.QueryRows("select scanned, strict, sourceReady, entries, cloud, folderId from storage_directory_cache "+
		"where mountId=? and path=?", mountID, path)
	if err != nil || len(rows) == 0 {
		return CacheRow{}, false, err
	}
	row := CacheRow{MountID: mountID, Path: path, Strict: intValue(rows[0]["strict"]) == 1,
		SourceReady: intValue(rows[0]["sourceReady"]) == 1, Cloud: stringValue(rows[0]["cloud"]),
		FolderID: stringValue(rows[0]["folderId"])}
	if scanned, ok := rows[0]["scanned"].(float64); ok {
		row.Scanned = time.Unix(int64(scanned), int64((scanned-float64(int64(scanned)))*1e9))
	}
	if err := json.Unmarshal([]byte(stringValue(rows[0]["entries"])), &row.Entries); err != nil {
		return CacheRow{}, false, nil
	}
	return row, true, nil
}

// Save implements CacheStore.
func (s *SQLCacheStore) Save(row CacheRow) error {
	encoded, err := json.Marshal(row.Entries)
	if err != nil {
		return err
	}
	_, err = s.store.Exec("insert or replace into storage_directory_cache(mountId,path,scanned,strict,sourceReady,entries,cloud,folderId) "+
		"values(?,?,?,?,?,?,?,?)", row.MountID, row.Path, float64(row.Scanned.UnixNano())/1e9,
		boolToInt(row.Strict), boolToInt(row.SourceReady), string(encoded), nullable(row.Cloud), nullable(row.FolderID))
	return err
}

// Forget implements CacheStore by dropping path and its subtree.
func (s *SQLCacheStore) Forget(mountID int64, path string) error {
	if path == "/" {
		return s.ForgetMount(mountID)
	}
	_, err := s.store.Exec("delete from storage_directory_cache where mountId=? and (path=? or (path>=? and path<?))",
		mountID, path, path+"/", path+"0")
	return err
}

// ForgetMount implements CacheStore.
func (s *SQLCacheStore) ForgetMount(mountID int64) error {
	_, err := s.store.Exec("delete from storage_directory_cache where mountId=?", mountID)
	return err
}

// ByFolder implements CacheStore.
func (s *SQLCacheStore) ByFolder(mountID int64, folderID string) (string, bool, error) {
	rows, err := s.store.QueryRows("select path from storage_directory_cache where mountId=? and folderId=? order by path limit 1",
		mountID, folderID)
	if err != nil || len(rows) == 0 {
		return "", false, err
	}
	return stringValue(rows[0]["path"]), true, nil
}

// ByCloudFolder implements CacheStore.
func (s *SQLCacheStore) ByCloudFolder(cloud, folderID string) (int64, string, bool, error) {
	rows, err := s.store.QueryRows("select mountId, path from storage_directory_cache where cloud=? and folderId=? order by mountId, path limit 1",
		cloud, folderID)
	if err != nil || len(rows) == 0 {
		return 0, "", false, err
	}
	return intValue(rows[0]["mountId"]), stringValue(rows[0]["path"]), true, nil
}

// MountCache implements CacheStore: cacheDays 0 disables caching for the mount.
func (s *SQLCacheStore) MountCache(mountID int64) (float64, int64, bool, error) {
	rows, err := s.store.QueryRows("select cacheDays, cacheEpoch from storage_mount where id=?", mountID)
	if err != nil || len(rows) == 0 {
		return 0, 0, false, err
	}
	return float64(intValue(rows[0]["cacheDays"])), intValue(rows[0]["cacheEpoch"]), true, nil
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return string(typed)
	case nil:
		return ""
	}
	return ""
}

func intValue(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case bool:
		if typed {
			return 1
		}
		return 0
	case nil:
		return 0
	}
	return 0
}
