package sync

import (
	"sort"
	gosync "sync"
)

// MemoryCacheStore keeps directory listings in memory.
type MemoryCacheStore struct {
	mutex  gosync.Mutex
	rows   map[int64]map[string]CacheRow
	mounts map[int64]CacheMount
}

// CacheMount is the persisted cache lifetime and identity epoch of a mount.
type CacheMount struct {
	Days  float64
	Epoch int64
}

// NewMemoryCacheStore builds an empty listing cache.
func NewMemoryCacheStore() *MemoryCacheStore {
	return &MemoryCacheStore{rows: map[int64]map[string]CacheRow{}, mounts: map[int64]CacheMount{}}
}

// SetMountCache registers a mount's cache lifetime; days 0 disables caching.
func (s *MemoryCacheStore) SetMountCache(mountID int64, days float64, epoch int64) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.mounts[mountID] = CacheMount{Days: days, Epoch: epoch}
}

// Load implements CacheStore.
func (s *MemoryCacheStore) Load(mountID int64, path string) (CacheRow, bool, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	row, ok := s.rows[mountID][path]
	return row, ok, nil
}

// Save implements CacheStore.
func (s *MemoryCacheStore) Save(row CacheRow) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.rows[row.MountID] == nil {
		s.rows[row.MountID] = map[string]CacheRow{}
	}
	row.Epoch = s.mounts[row.MountID].Epoch
	s.rows[row.MountID][row.Path] = row
	return nil
}

// Forget implements CacheStore by dropping path and its subtree.
func (s *MemoryCacheStore) Forget(mountID int64, path string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for key := range s.rows[mountID] {
		if pathWithin(key, path) {
			delete(s.rows[mountID], key)
		}
	}
	return nil
}

// ForgetMount implements CacheStore.
func (s *MemoryCacheStore) ForgetMount(mountID int64) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.rows, mountID)
	return nil
}

// ByFolder implements CacheStore.
func (s *MemoryCacheStore) ByFolder(mountID int64, folderID string) (string, bool, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	paths := make([]string, 0, len(s.rows[mountID]))
	for path, row := range s.rows[mountID] {
		if row.FolderID == folderID {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return "", false, nil
	}
	return paths[0], true, nil
}

// ByCloudFolder implements CacheStore.
func (s *MemoryCacheStore) ByCloudFolder(cloud, folderID string) (int64, string, bool, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for mountID, rows := range s.rows {
		paths := make([]string, 0, len(rows))
		for path, row := range rows {
			if row.Cloud == cloud && row.FolderID == folderID {
				paths = append(paths, path)
			}
		}
		sort.Strings(paths)
		if len(paths) > 0 {
			return mountID, paths[0], true, nil
		}
	}
	return 0, "", false, nil
}

// MountCache implements CacheStore.
func (s *MemoryCacheStore) MountCache(mountID int64) (float64, int64, bool, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	mount, ok := s.mounts[mountID]
	return mount.Days, mount.Epoch, ok, nil
}
