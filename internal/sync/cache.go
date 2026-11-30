package sync

// Directory listings, the Go peer of common/directoryCache.py.
//
// A cloud parent id reconciles cache edits; it never authorizes I/O. The cache
// is only ever a shortcut for a listing a driver would otherwise repeat, so a
// stale or partial row can never widen a plan: reads that authorize a deletion
// pass strict=true, reads that must be complete pass source=true, and a scan
// records its result only when nothing invalidated it meanwhile.

import (
	"sort"
	"strings"
	gosync "sync"
	"time"
)

// CacheEntry is one cached directory child as stored in the entries column.
type CacheEntry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
	Size  *int64 `json:"size"`
}

// CacheRow is one storage_directory_cache row.
type CacheRow struct {
	MountID     int64
	Path        string
	Scanned     time.Time
	Strict      bool
	SourceReady bool
	Entries     []CacheEntry
	Cloud       string
	FolderID    string
	Epoch       int64
}

// CacheStore persists listings. The SQL implementation lives in store_sqlite.go.
type CacheStore interface {
	Load(mountID int64, path string) (CacheRow, bool, error)
	Save(row CacheRow) error
	// Forget drops path and everything below it.
	Forget(mountID int64, path string) error
	// ForgetMount drops every listing of one mount.
	ForgetMount(mountID int64) error
	// ByFolder returns the first cached path of a cloud folder id on a mount.
	ByFolder(mountID int64, folderID string) (string, bool, error)
	// ByCloudFolder finds any mount that cached a cloud folder id.
	ByCloudFolder(cloud, folderID string) (int64, string, bool, error)
	// MountCache reads the configured lifetime and identity epoch of a mount.
	MountCache(mountID int64) (days float64, epoch int64, ok bool, err error)
}

// DirectoryCache serves and maintains listings for one process.
type DirectoryCache struct {
	store    CacheStore
	clock    func() time.Time
	mutex    gosync.Mutex
	revision int64
	active   []*ScanToken
}

// ScanToken marks one in-flight listing. A token is invalidated when any entry
// changes while its listing is being read.
type ScanToken struct {
	MountID  int64
	Path     string
	stale    bool
	revision int64
}

// NewDirectoryCache builds a cache over store. A nil store keeps everything in
// memory, which is what a single run without persistence needs.
func NewDirectoryCache(store CacheStore) *DirectoryCache {
	if store == nil {
		store = NewMemoryCacheStore()
	}
	return &DirectoryCache{store: store, clock: time.Now}
}

func normalizeCachePath(path string) string {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		return "/"
	}
	return trimmed
}

// Scan opens a listing window.
func (c *DirectoryCache) Scan(mountID int64, path string) *ScanToken {
	token := &ScanToken{MountID: mountID, Path: normalizeCachePath(path)}
	c.mutex.Lock()
	token.revision = c.revision
	c.active = append(c.active, token)
	c.mutex.Unlock()
	return token
}

// Close retires a token. Record must be called before Close.
func (c *DirectoryCache) Close(token *ScanToken) {
	if token == nil {
		return
	}
	c.mutex.Lock()
	for index, item := range c.active {
		if item == token {
			c.active = append(c.active[:index], c.active[index+1:]...)
			break
		}
	}
	c.mutex.Unlock()
}

// Read returns a cached listing. strict refuses a row recorded by a lenient
// scan; source refuses a row that a mutating operation has invalidated.
func (c *DirectoryCache) Read(mountID int64, path string, strict, source bool) ([]Entry, bool) {
	path = normalizeCachePath(path)
	days, epoch, ok, err := c.store.MountCache(mountID)
	if err != nil || (ok && days == 0) {
		return nil, false
	}
	if !ok {
		days = 30
	}
	row, found, err := c.store.Load(mountID, path)
	if err != nil || !found {
		return nil, false
	}
	if row.Epoch != 0 && epoch != 0 && row.Epoch != epoch {
		return nil, false
	}
	if days > 0 && c.clock().Sub(row.Scanned) >= time.Duration(days*float64(24*time.Hour)) {
		_ = c.store.Forget(mountID, path)
		return nil, false
	}
	if strict && !row.Strict {
		return nil, false
	}
	if source && !row.SourceReady {
		return nil, false
	}
	entries := make([]Entry, 0, len(row.Entries))
	for _, item := range row.Entries {
		entry := Entry{Path: item.Name, IsDir: item.IsDir}
		if !item.IsDir && item.Size != nil {
			size := *item.Size
			entry.Size = &size
		}
		entries = append(entries, entry)
	}
	return entries, true
}

// Record stores a listing unless something changed while it was being read.
func (c *DirectoryCache) Record(token *ScanToken, entries []Entry, strict bool, identity *CacheFolder) {
	if token == nil {
		return
	}
	c.mutex.Lock()
	fresh := !token.stale && c.revision == token.revision
	c.mutex.Unlock()
	if !fresh {
		return
	}
	row := CacheRow{MountID: token.MountID, Path: token.Path, Scanned: c.clock(), Strict: strict, SourceReady: true}
	row.Entries = make([]CacheEntry, 0, len(entries))
	for _, entry := range entries {
		item := CacheEntry{Name: entry.Path, IsDir: entry.IsDir}
		if !entry.IsDir && entry.Size != nil {
			size := *entry.Size
			item.Size = &size
		}
		row.Entries = append(row.Entries, item)
	}
	sort.SliceStable(row.Entries, func(i, j int) bool {
		if row.Entries[i].IsDir != row.Entries[j].IsDir {
			return row.Entries[i].IsDir
		}
		return strings.ToLower(row.Entries[i].Name) < strings.ToLower(row.Entries[j].Name)
	})
	if identity != nil {
		row.Cloud, row.FolderID = identity.Cloud, identity.FolderID
	}
	_ = c.store.Save(row)
}

// CacheFolder is the cloud identity a listing was taken from.
type CacheFolder struct{ Cloud, FolderID string }

// Change patches the cache after one entry changed. kind is "file", "directory",
// "delete" or "unknown"; size is the new file size.
func (c *DirectoryCache) Change(mountID int64, path, kind string, size *int64) {
	path = normalizeCachePath(path)
	c.mutex.Lock()
	c.revision++
	for _, token := range c.active {
		if token.MountID == mountID {
			if invalidates(token.Path, path, kind) {
				token.stale = true
			}
		}
	}
	c.mutex.Unlock()
	if path == "/" {
		_ = c.store.ForgetMount(mountID)
		return
	}
	parent, name := cacheSplit(path)
	if kind != "directory" {
		_ = c.store.Forget(mountID, path)
	}
	if kind == "unknown" {
		// A created parent cannot be located reliably: drop the parent instead.
		_ = c.store.Forget(mountID, parent)
		return
	}
	c.patch(mountID, parent, name, kind, size)
	if kind != "delete" {
		for parent != "/" {
			parent, name = cacheSplit(parent)
			c.patch(mountID, parent, name, "directory", nil)
		}
	}
}

func invalidates(active, path, kind string) bool {
	if active == "/" {
		return true
	}
	parent, _ := cacheSplit(path)
	switch {
	case active == parent:
		return true
	case kind != "directory" && (active == path || strings.HasPrefix(active, path+"/")):
		return true
	case kind != "delete" && strings.HasPrefix(parent, strings.TrimSuffix(active, "/")+"/"):
		return true
	}
	return false
}

// patch edits one cached parent listing in place. A missing parent row is left
// alone: an absent listing is unknown, never an empty directory.
func (c *DirectoryCache) patch(mountID int64, parent, name, kind string, size *int64) {
	row, found, err := c.store.Load(mountID, parent)
	if err != nil || !found {
		return
	}
	for _, item := range row.Entries {
		if item.Name != name && strings.EqualFold(item.Name, name) {
			// A case-only collision behaves differently per filesystem: re-list.
			_ = c.store.Forget(mountID, parent)
			return
		}
	}
	if kind == "directory" {
		matches := make([]CacheEntry, 0, 2)
		for _, item := range row.Entries {
			if item.Name == name {
				matches = append(matches, item)
			}
		}
		if len(matches) == 1 && matches[0].IsDir {
			return
		}
	}
	kept := make([]CacheEntry, 0, len(row.Entries)+1)
	for _, item := range row.Entries {
		if item.Name == name {
			continue
		}
		kept = append(kept, item)
	}
	if kind != "delete" {
		item := CacheEntry{Name: name, IsDir: kind == "directory"}
		if !item.IsDir && size != nil {
			value := *size
			item.Size = &value
		}
		kept = append(kept, item)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].IsDir != kept[j].IsDir {
			return kept[i].IsDir
		}
		return strings.ToLower(kept[i].Name) < strings.ToLower(kept[j].Name)
	})
	row.Entries = kept
	if kind == "file" {
		row.SourceReady = false
	}
	_ = c.store.Save(row)
}

func cacheSplit(path string) (string, string) {
	cut := strings.LastIndex(path, "/")
	if cut <= 0 {
		return "/", strings.TrimPrefix(path, "/")
	}
	return path[:cut], path[cut+1:]
}

// AliasPath maps path from one mount onto a sibling mount of the same cloud
// drive, using previously listed folders only (no drive I/O). It returns "/"
// when no mapping is known, because a wrong alias is worse than a cache miss.
func (c *DirectoryCache) AliasPath(sourceMount int64, path string, otherMount int64, otherRootFolder, sourceRootFolder string) string {
	path = normalizeCachePath(path)
	if root, ok, err := c.store.ByFolder(sourceMount, folderOrRoot(otherRootFolder)); err == nil && ok {
		if relative, mapped := relativeTo(root, path); mapped {
			return relative
		}
	}
	if root, ok, err := c.store.ByFolder(otherMount, folderOrRoot(sourceRootFolder)); err == nil && ok {
		return normalizeCachePath(root + "/" + strings.TrimPrefix(path, "/"))
	}
	for at := path; at != "/"; at, _ = cacheSplit(at) {
		row, found, err := c.store.Load(sourceMount, at)
		if err != nil || !found || row.Cloud == "" || row.FolderID == "" {
			continue
		}
		if mountID, mapped, ok, err := c.store.ByCloudFolder(row.Cloud, row.FolderID); err == nil && ok && mountID == otherMount {
			remainder := strings.TrimPrefix(path, at)
			return normalizeCachePath(mapped + "/" + strings.TrimPrefix(remainder, "/"))
		}
	}
	return "/"
}

func folderOrRoot(folder string) string {
	if strings.TrimSpace(folder) == "" {
		return "root"
	}
	return folder
}

func relativeTo(parent, child string) (string, bool) {
	if child == parent || strings.HasPrefix(parent, strings.TrimSuffix(child, "/")+"/") {
		return "/", true
	}
	prefix := strings.TrimSuffix(parent, "/") + "/"
	if strings.HasPrefix(child, prefix) {
		return normalizeCachePath("/" + strings.TrimPrefix(child, prefix)), true
	}
	return "", false
}
