package sync

import (
	"context"
	"errors"
	"io/fs"
	"strings"

	"taosync/internal/engine"
	"taosync/internal/openlist"
	"taosync/internal/storage"
)

// mountResolver is implemented by the built-in engine: it turns a virtual path
// into (mount, path inside the mount), which is what a cache row is keyed by.
type mountResolver interface {
	Resolve(value string) (engine.Mount, string, error)
}

// listOptions describes one directory listing request.
type listOptions struct {
	// Path is the virtual path of the directory, with a trailing slash.
	Path string
	// Root is the compared root, used by the exclude matcher.
	Root string
	// Base is the directory path relative to Root ("" or "a/b/").
	Base   string
	Source bool
	// FirstTarget is the first destination of a multi-target job: it scans the
	// source for real, later destinations may reuse a cached source listing.
	FirstTarget bool
	// Fresh refuses the cache; deletions and move decisions need a live view.
	Fresh bool
	// Strict refuses a listing that a lenient scan recorded.
	Strict bool
}

// listDir returns the children of one directory, relative to the compared root.
func (r *run) listDir(ctx context.Context, options listOptions) ([]Entry, error) {
	if err := storage.CheckCancel(ctx); err != nil {
		return nil, err
	}
	useCache := options.Source && !options.FirstTarget
	if !useCache {
		if options.Source {
			useCache = r.runner.Job.UseCacheS
		} else {
			useCache = r.runner.Job.UseCacheT
		}
	}
	// A cached source view must never authorize a deletion, and a periodic full
	// comparison must not certify itself from an old listing.
	if r.internalClient() && (options.Fresh || (r.runner.Job.SourceMode == 1 && r.fullCompare) ||
		(options.Source && r.runner.Job.Method == MethodFullSync)) {
		useCache = false
	}
	interval := r.runner.Job.ScanIntervalT
	if options.Source {
		interval = r.runner.Job.ScanIntervalS
	}
	if useCache {
		if entries, ok := r.readCache(ctx, options); ok {
			return r.filterListing(entries), nil
		}
	}
	spec := matcherOf(r.runner.Job.Exclude)
	var token *ScanToken
	var mount engine.Mount
	var relative string
	if resolver, ok := r.runner.Client.(mountResolver); ok && r.runner.Cache != nil {
		var err error
		mount, relative, err = resolver.Resolve(options.Path)
		if err == nil {
			token = r.runner.Cache.Scan(mount.ID, relative)
			defer r.runner.Cache.Close(token)
			spec = nil
		}
	}
	details, err := r.runner.Client.FileListDetail(ctx, options.Path, boolInt(useCache), interval,
		spec, options.Root)
	if err != nil {
		return nil, r.recordListFailure(ctx, options, err)
	}
	entries := make([]Entry, 0, len(details))
	for key, detail := range details {
		name := strings.TrimSuffix(key, "/")
		entry := Entry{
			Path:          options.Base + name,
			IsDir:         detail.IsDir,
			Fingerprint:   detail.Fingerprint,
			ContentHashes: normalizeHashes(detail.ContentHashes),
		}
		if !detail.IsDir {
			var size int64
			if detail.Size != nil {
				size = *detail.Size
			}
			entry.Size = &size
		}
		entries = append(entries, entry)
	}
	if token != nil {
		r.recordCache(token, mount, relative, options, entries)
		return r.filterListing(entries), nil
	}
	return entries, nil
}

// internalClient reports the built-in engine. Only its backends compute whole-file
// digests and answer from the local listing cache, so both the trusted-hash rule and
// the cache forcing key off this test.
func (r *run) internalClient() bool {
	_, ok := r.runner.Client.(mountResolver)
	return ok
}

// readCache serves a listing from the directory cache when the client can name
// the mount it belongs to and the row satisfies the requested guarantees.
func (r *run) readCache(ctx context.Context, options listOptions) ([]Entry, bool) {
	if r.runner.Cache == nil {
		return nil, false
	}
	resolver, ok := r.runner.Client.(mountResolver)
	if !ok {
		return nil, false
	}
	mount, relative, err := resolver.Resolve(options.Path)
	if err != nil {
		return nil, false
	}
	entries, hit := r.runner.Cache.Read(mount.ID, relative, options.Strict, options.Source)
	if !hit {
		return nil, false
	}
	for index := range entries {
		entries[index].Path = options.Base + entries[index].Path
	}
	return entries, true
}

// recordCache stores the listing a driver just produced. The cache only ever
// repeats what a driver already returned.
func (r *run) recordCache(token *ScanToken, mount engine.Mount, relative string, options listOptions, entries []Entry) {
	local := make([]Entry, len(entries))
	for index, entry := range entries {
		local[index] = entry
		local[index].Path = strings.TrimPrefix(strings.TrimPrefix(entry.Path, options.Base), "/")
	}
	r.runner.Cache.Record(token, local, options.Strict, cloudIdentity(mount, relative))
}

// cloudIdentity keeps the cloud folder id a listing was taken from so a sibling
// mount can be mapped onto it later.
func cloudIdentity(mount engine.Mount, relative string) *CacheFolder {
	driver, ok := mount.Driver.(*storage.AliyunDriver)
	if !ok {
		return nil
	}
	cloud, folder := driver.CachedFolderIdentity(relative)
	if cloud == "" || folder == "" {
		return nil
	}
	return &CacheFolder{Cloud: cloud, FolderID: folder}
}

// invalidate tells the cache that one entry changed, so later listings re-read it.
func (r *run) invalidate(ctx context.Context, path, kind string, size *int64) {
	if r.runner.Cache == nil {
		return
	}
	resolver, ok := r.runner.Client.(mountResolver)
	if !ok {
		return
	}
	mount, relative, err := resolver.Resolve(path)
	if err != nil {
		return
	}
	if client, ok := r.runner.Client.(*engine.InternalClient); ok {
		client.EachAlias(mount, relative, func(other engine.Mount, mapped string, unknown bool) {
			if !unknown && mapped == "/" && mount.DriverType == "aliyun" && relative != "/" {
				mapped = r.runner.Cache.AliasPath(mount.ID, relative, other.ID, other.Config.String("root_folder_id"), mount.Config.String("root_folder_id"))
			}
			change := kind
			if unknown || mapped == "/" {
				change = "unknown"
			}
			r.runner.Cache.Change(other.ID, mapped, change, size)
		})
	}
	r.runner.Cache.Change(mount.ID, relative, kind, size)
}

// recordListFailure turns a listing error into the frozen records: a root
// failure ends the task as failed, a sub-directory failure stays an item.
func (r *run) recordListFailure(ctx context.Context, options listOptions, err error) error {
	if options.Source && options.FirstTarget {
		r.sourceAttempted = true
		r.sourceFailed = true
	}
	code := CodeScanError
	params := []string{"dst", err.Error()}
	if options.Source {
		params = []string{"src", err.Error()}
	}
	typed := &Error{Code: code, Params: params}
	if cancelled(err) {
		return err
	}
	if options.Path == NormalizeRoot(options.Root) {
		r.recordRootFailure(typed, options.Source)
	}
	item := Item{TaskID: r.taskID, IsPath: true, Status: StatusFailed, Type: TypeCopy,
		CreateTime: r.now().Unix(), Reason: typed, ErrMsg: text(message(typed))}
	if options.Source {
		item.SrcPath = text(NormalizeRoot(options.Path))
	} else {
		item.DstPath = text(NormalizeRoot(options.Path))
	}
	r.record(item)
	return err
}

func cancelled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, storage.ErrCancelled) || errors.Is(err, fs.ErrClosed)
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func matcherOf(exclude *Exclude) openlist.Matcher {
	if exclude.Empty() {
		return nil
	}
	return exclude
}

func (r *run) filterListing(entries []Entry) []Entry {
	spec := r.runner.Job.Exclude
	if spec.Empty() {
		return entries
	}
	kept := entries[:0]
	for _, e := range entries {
		if !spec.MatchFile(e.dirPath()) {
			kept = append(kept, e)
		}
	}
	return kept
}
