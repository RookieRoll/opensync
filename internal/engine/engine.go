// Package engine selects the remote client for one engine row.
//
// The persisted engine column keeps its historical spelling: engineType with
// the default "alist" for an external OpenList instance, and "taosync" for the
// built-in client that serves taosync://internal. The protected marker on the
// built-in row is unchanged.
package engine

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"opensync/internal/openlist"
	"opensync/internal/storage"
)

// Persisted engine types and the built-in URL.
const (
	EngineTypeAlist   = "alist"
	EngineTypeTaosync = "taosync"
	InternalURL       = "taosync://internal"
	BuiltinUserName   = "opensync"
)

// Copy concurrency bounds shared with the API layer.
const (
	DefaultCopyConcurrency = 5
	MinCopyConcurrency     = 1
	MaxCopyConcurrency     = 100
)

// ErrNotImplemented reports an operation a backend cannot serve.
var ErrNotImplemented = storage.ErrNotImplemented

// Engine is one row of the persisted engine table.
type Engine struct {
	ID              int64
	Type            string
	URL             string
	Token           string
	Remark          string
	CopyConcurrency int
	Protected       bool
}

// Normalize applies the persisted defaults: an empty type is the external
// OpenList client and an empty concurrency is 5.
func (e Engine) Normalize() Engine {
	out := e
	if strings.TrimSpace(out.Type) == "" {
		out.Type = EngineTypeAlist
	}
	if out.CopyConcurrency <= 0 {
		out.CopyConcurrency = DefaultCopyConcurrency
	}
	return out
}

// IsInternal reports the built-in client.
func (e Engine) IsInternal() bool { return e.Normalize().Type == EngineTypeTaosync }

// Mount is one storage directory row plus its live driver.
type Mount struct {
	ID              int64
	Name            string
	DriverType      string
	Config          storage.Config
	Driver          storage.Driver
	DriverError     error
	CopyConcurrency int
	// Passphrase is the recovered crypt key for a crypt mount. Opening the
	// sealed value belongs to the configuration layer.
	Passphrase string
	// TargetMountID is the backing mount of a crypt view.
	TargetMountID int64
	// TargetPath is the backing subtree of a crypt view.
	TargetPath string
	// EncryptDirNames keeps directory names encrypted in a crypt view.
	EncryptDirNames bool
}

// MountProvider loads the storage directories of one engine. The repository
// layer implements it; the engine package never touches the database.
type MountProvider interface {
	Mounts(ctx context.Context, engineID int64) ([]Mount, error)
}

// Client is the AList-compatible surface both engines implement.
type Client interface {
	User() string
	AlistID() int64
	FileListDetail(ctx context.Context, path string, useCache int, scanInterval time.Duration, spec openlist.Matcher, rootPath string) (map[string]openlist.Detail, error)
	FileList(ctx context.Context, path string, useCache int, scanInterval time.Duration, spec openlist.Matcher, rootPath string) (map[string]any, error)
	FilePathList(ctx context.Context, path string) ([]openlist.PathRef, error)
	FileDetail(ctx context.Context, directory, name string) (*openlist.Detail, error)
	Mkdir(ctx context.Context, path string) error
	DeleteFile(ctx context.Context, path string, names []string) error
	CopyFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error)
	MoveFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error)
	RelocateFile(ctx context.Context, source, destination string) (string, error)
	RenameFile(ctx context.Context, path, name string) (string, error)
	TaskInfo(ctx context.Context, taskID string) (openlist.Task, error)
	CopyTaskDone(ctx context.Context) ([]openlist.Task, error)
	CopyTaskUnDone(ctx context.Context) ([]openlist.Task, error)
	CopyTaskRetry(ctx context.Context, taskID string) error
	CopyTaskClearSucceeded(ctx context.Context) error
	CopyTaskDelete(ctx context.Context, taskID string) error
	CopyTaskCancel(ctx context.Context, taskID string) error
	CheckWait(ctx context.Context, path string, scanInterval time.Duration)
}

// New builds the client for one engine row. An external engine validates its
// token through /api/me; the built-in engine never leaves the process.
func New(ctx context.Context, row Engine, provider MountProvider) (Client, error) {
	engineRow := row.Normalize()
	if engineRow.IsInternal() {
		return NewInternalClient(ctx, engineRow, provider)
	}
	if strings.TrimSpace(engineRow.URL) == "" {
		return nil, errors.New("engine url is required")
	}
	client, err := openlist.New(ctx, engineRow.URL, engineRow.Token, engineRow.ID)
	if err != nil {
		return nil, err
	}
	return newOpenListAdapter(client), nil
}

// Registry caches one client per engine id. Construction happens under a
// per-engine lock so one offline instance cannot block the others.
type Registry struct {
	provider MountProvider

	mutex   sync.Mutex
	clients map[int64]*cachedClient
	locks   map[int64]*sync.Mutex
}

type cachedClient struct {
	client  Client
	users   int
	retired bool
}

// NewRegistry returns an engine client registry.
func NewRegistry(provider MountProvider) *Registry {
	return &Registry{provider: provider, clients: map[int64]*cachedClient{}, locks: map[int64]*sync.Mutex{}}
}

// Invalidate drops a cached client after an engine row changed.
func (r *Registry) Invalidate(engineID int64) {
	lock := r.engineLock(engineID)
	lock.Lock()
	defer lock.Unlock()
	r.mutex.Lock()
	entry := r.clients[engineID]
	delete(r.clients, engineID)
	if entry != nil {
		entry.retired = true
	}
	closeNow := entry != nil && entry.users == 0
	r.mutex.Unlock()
	if closeNow {
		closeClient(entry.client)
	}
}

// Client returns the cached client, building it on first use.
func (r *Registry) Client(ctx context.Context, row Engine) (Client, error) {
	engineRow := row.Normalize()
	r.mutex.Lock()
	cached, ok := r.clients[engineRow.ID]
	if ok {
		r.retain(cached, ctx)
	}
	r.mutex.Unlock()
	if ok {
		return cached.client, nil
	}
	lock := r.engineLock(engineRow.ID)
	lock.Lock()
	defer lock.Unlock()
	r.mutex.Lock()
	cached, ok = r.clients[engineRow.ID]
	if ok {
		r.retain(cached, ctx)
	}
	r.mutex.Unlock()
	if ok {
		return cached.client, nil
	}
	client, err := New(ctx, engineRow, r.provider)
	if err != nil {
		return nil, err
	}
	r.mutex.Lock()
	entry := &cachedClient{client: client}
	r.clients[engineRow.ID] = entry
	r.retain(entry, ctx)
	r.mutex.Unlock()
	return client, nil
}

// retain runs with r.mutex held. Request and sync-run contexts release their
// client when they finish, allowing an invalidated client to drain first.
func (r *Registry) retain(entry *cachedClient, ctx context.Context) {
	if ctx.Done() == nil {
		return
	}
	entry.users++
	context.AfterFunc(ctx, func() {
		r.mutex.Lock()
		entry.users--
		closeNow := entry.retired && entry.users == 0
		r.mutex.Unlock()
		if closeNow {
			closeClient(entry.client)
		}
	})
}

func closeClient(client Client) {
	if closer, ok := client.(io.Closer); ok {
		_ = closer.Close()
	}
}

// Close releases cached engine clients after their requests have finished.
func (r *Registry) Close() error {
	r.mutex.Lock()
	ids := make([]int64, 0, len(r.clients))
	for id := range r.clients {
		ids = append(ids, id)
	}
	r.mutex.Unlock()
	for _, id := range ids {
		r.Invalidate(id)
	}
	return nil
}

func (r *Registry) engineLock(engineID int64) *sync.Mutex {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	lock, ok := r.locks[engineID]
	if !ok {
		lock = &sync.Mutex{}
		r.locks[engineID] = lock
	}
	return lock
}

// ClientRegistry is the interface the API layer needs from Registry.
type ClientRegistry interface {
	Client(ctx context.Context, row Engine) (Client, error)
	Invalidate(engineID int64)
}

// ValidateCopyConcurrency accepts an integer between 1 and 100.
func ValidateCopyConcurrency(value int) (int, error) {
	if value < MinCopyConcurrency || value > MaxCopyConcurrency {
		return 0, errors.New("copy concurrency must be an integer between 1 and 100")
	}
	return value, nil
}

// CopyLimiter bounds concurrent copies for one engine or mount.
type CopyLimiter struct {
	mutex  sync.Mutex
	limit  int
	active int
}

// NewCopyLimiter builds a limiter with a validated limit.
func NewCopyLimiter(limit int) *CopyLimiter {
	validated, err := ValidateCopyConcurrency(limit)
	if err != nil {
		validated = DefaultCopyConcurrency
	}
	return &CopyLimiter{limit: validated}
}

// TryAcquire reserves one copy slot.
func (l *CopyLimiter) TryAcquire() bool {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.active >= l.limit {
		return false
	}
	l.active++
	return true
}

// Release returns a slot.
func (l *CopyLimiter) Release() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.active > 0 {
		l.active--
	}
}

// SetLimit replaces the limit after it was persisted.
func (l *CopyLimiter) SetLimit(limit int) error {
	validated, err := ValidateCopyConcurrency(limit)
	if err != nil {
		return err
	}
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.limit = validated
	return nil
}

// Limit reports the current bound.
func (l *CopyLimiter) Limit() int {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.limit
}
