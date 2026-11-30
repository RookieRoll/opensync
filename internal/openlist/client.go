// Package openlist is the Go peer of the frozen AList client.
//
// Naming boundary: every new internal identifier here uses OpenList, while the
// wire protocol and persisted values keep their historical spelling so existing
// databases, saved engines and remote instances continue to work unchanged:
//
//   - HTTP routes and JSON bodies are unchanged (/api/me, /api/fs/list,
//     /api/fs/get, /api/fs/mkdir, /api/fs/remove, /api/fs/copy, /api/fs/move,
//     /api/admin/task/copy/*, /api/admin/storage/list).
//   - The persisted engine column stays engineType with the historical default
//     "alist"; the built-in engine keeps engineType "taosync", the protected
//     marker and the taosync://internal URL.
//   - The saved primary key stays alistId, including on the new OpenListClient
//     (AlistID field) and on the /svr/alist route handled by the API layer.
//   - The token is sent unchanged in the Authorization header.
package openlist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"taosync/internal/storage"
)

// Reserved names and limits from the frozen client.
const (
	ListPageSize          = 200
	StorageCacheSeconds   = 300
	DefaultRequestTimeout = 300 * time.Second
)

// NoCacheDrivers lists backends that do not cache directory listings. Sending
// refresh=true to them has no effect, but an OpenList local storage with folder
// sizes enabled recomputes the whole storage on every refresh (#218).
var NoCacheDrivers = map[string]bool{"local": true}

// Errors reported by this client. Callers branch with errors.Is.
var (
	ErrUnauthorized       = errors.New("openlist_un_auth")
	ErrConnect            = errors.New("alist_connect_fail")
	ErrAddressIncorrect   = errors.New("address_incorrect")
	ErrIncompletePage     = errors.New("alist_incomplete_directory_page")
	ErrDuplicatePage      = errors.New("alist_duplicate_directory_page")
)

// CodeError is a non-200 business code returned by the server.
type CodeError struct {
	Code    int
	Message string
}

func (e *CodeError) Error() string {
	return fmt.Sprintf("openlist returned code %d: %s", e.Code, e.Message)
}

// Matcher filters children by their path relative to the sync root.
type Matcher interface {
	MatchFile(path string) bool
}

// Detail is one normalized directory entry (the frozen fileListDetailApi shape).
type Detail struct {
	Name          string            `json:"name"`
	IsDir         bool              `json:"isDir"`
	Size          *int64            `json:"size"`
	Fingerprint   string            `json:"fingerprint,omitempty"`
	ContentHashes map[string]string `json:"contentHashes,omitempty"`
	SHA1          string            `json:"sha1,omitempty"`
	CreatedAt     *time.Time        `json:"-"`
	ModifiedAt    *time.Time        `json:"-"`
}

// PathRef is one directory reference returned by FilePathList.
type PathRef struct {
	Path string `json:"path"`
}

// Task is one copy/move task from the admin task API.
type Task struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	State    int     `json:"state"`
	Status   string  `json:"status"`
	Progress float64 `json:"progress"`
	Error    string  `json:"error"`
}

// IntervalGate spaces requests that share one top-level directory.
type IntervalGate struct {
	mutex  sync.Mutex
	last   map[string]time.Time
}

// Wait blocks until the interval for key elapsed.
func (g *IntervalGate) Wait(ctx context.Context, key string, interval time.Duration) {
	if interval <= 0 {
		return
	}
	g.mutex.Lock()
	if g.last == nil {
		g.last = map[string]time.Time{}
	}
	wait := interval - time.Since(g.last[key])
	g.last[key] = time.Now().Add(max(wait, 0))
	g.mutex.Unlock()
	if wait <= 0 {
		return
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func max(left, right time.Duration) time.Duration {
	if left > right {
		return left
	}
	return right
}

// Client talks to one OpenList instance with a saved token.
type Client struct {
	URL     string
	Token   string
	AlistID int64
	User    string

	http     *http.Client
	waitGate IntervalGate

	mutex        sync.Mutex
	drivers      map[string]string
	driversTime  time.Time
}

type listItem struct {
	Name            string          `json:"name"`
	IsDir           bool            `json:"is_dir"`
	Size            int64           `json:"size"`
	Modified        string          `json:"modified"`
	UpdatedAt       string          `json:"updated_at"`
	HashInfo        json.RawMessage `json:"hash_info"`
	Hash            string          `json:"hash"`
	Sign            string          `json:"sign"`
	Thumb           string          `json:"thumb"`
	Type            int             `json:"type"`
}

// New validates the connection with /api/me, matching the frozen constructor.
func New(ctx context.Context, baseURL, token string, alistID int64) (*Client, error) {
	client := &Client{
		URL:     strings.TrimRight(baseURL, "/"),
		Token:   token,
		AlistID: alistID,
		http:    &http.Client{Timeout: DefaultRequestTimeout},
	}
	if client.URL == "" {
		return nil, ErrAddressIncorrect
	}
	user, err := client.me(ctx)
	if err != nil {
		return nil, err
	}
	client.User = user
	return client, nil
}

// SetHTTPClient replaces the HTTP client (tests use an isolated stand-in).
func (c *Client) SetHTTPClient(client *http.Client) { c.http = client }

func (c *Client) me(ctx context.Context) (string, error) {
	var payload struct {
		Username string `json:"username"`
	}
	if err := c.get(ctx, "/api/me", nil, &payload); err != nil {
		return "", err
	}
	if payload.Username == "" {
		return "", ErrUnauthorized
	}
	return payload.Username, nil
}

// Request issues one API call and unwraps the data field. A 401 or a business
// code other than 200 becomes an error; the token is never refreshed here
// because the frozen client stores an explicit token per engine.
func (c *Client) Request(ctx context.Context, method, endpoint string, data any, params url.Values) (json.RawMessage, error) {
	if err := storage.CheckCancel(ctx); err != nil {
		return nil, err
	}
	target := c.URL + endpoint
	if len(params) > 0 {
		target += "?" + params.Encode()
	}
	var body io.Reader
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, strings.ToUpper(method), target, body)
	if err != nil {
		return nil, ErrAddressIncorrect
	}
	if data != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		request.Header.Set("Authorization", c.Token)
	}
	response, err := c.http.Do(request)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrConnect, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	envelope := struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}{}
	if response.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrConnect, err)
		}
	} else {
		envelope.Code = response.StatusCode
		envelope.Message = response.Status
	}
	if envelope.Code != http.StatusOK {
		if envelope.Code == http.StatusUnauthorized {
			return nil, ErrUnauthorized
		}
		return nil, &CodeError{Code: envelope.Code, Message: envelope.Message}
	}
	return envelope.Data, nil
}

func (c *Client) get(ctx context.Context, endpoint string, params url.Values, target any) error {
	data, err := c.Request(ctx, http.MethodGet, endpoint, nil, params)
	if err != nil {
		return err
	}
	if target == nil {
		return nil
	}
	return json.Unmarshal(data, target)
}

func (c *Client) post(ctx context.Context, endpoint string, data any, target any) error {
	raw, err := c.Request(ctx, http.MethodPost, endpoint, data, nil)
	if err != nil {
		return err
	}
	if target == nil {
		return nil
	}
	return json.Unmarshal(raw, target)
}

// CheckWait spaces requests that share one top-level directory.
func (c *Client) CheckWait(ctx context.Context, path string, interval time.Duration) {
	if interval <= 0 {
		return
	}
	trimmed := strings.TrimPrefix(path, "/")
	first := trimmed
	if index := strings.IndexByte(trimmed, '/'); index >= 0 {
		first = trimmed[:index]
	}
	c.waitGate.Wait(ctx, first, interval)
}

func (c *Client) storageDriverMap(ctx context.Context) map[string]string {
	c.mutex.Lock()
	if c.drivers != nil && time.Since(c.driversTime) < StorageCacheSeconds*time.Second {
		cached := c.drivers
		c.mutex.Unlock()
		return cached
	}
	c.mutex.Unlock()
	drivers := map[string]string{}
	var payload struct {
		Content []struct {
			MountPath string `json:"mount_path"`
			Driver    string `json:"driver"`
		} `json:"content"`
	}
	// Non-admin tokens and older servers cannot list storages; keep the frozen
	// fallback (always refresh) in that case.
	if err := c.get(ctx, "/api/admin/storage/list", nil, &payload); err == nil {
		for _, item := range payload.Content {
			mount := "/" + strings.Trim(item.MountPath, "/")
			drivers[mount] = strings.ToLower(strings.TrimSpace(item.Driver))
		}
	}
	c.mutex.Lock()
	c.drivers = drivers
	c.driversTime = time.Now()
	c.mutex.Unlock()
	return drivers
}

// ShouldRefresh reports whether a listing request must ask for a refresh.
func (c *Client) ShouldRefresh(ctx context.Context, path string, useCache int) bool {
	if useCache == 1 {
		return false
	}
	normalized := "/" + strings.Trim(path, "/")
	bestMount := ""
	bestDriver := ""
	for mount, driver := range c.storageDriverMap(ctx) {
		if normalized == mount || strings.HasPrefix(normalized, mount+"/") {
			if len(mount) > len(bestMount) {
				bestMount, bestDriver = mount, driver
			}
		}
	}
	return !(bestMount != "" && NoCacheDrivers[bestDriver])
}

func (c *Client) directoryEntries(ctx context.Context, path string, useCache int, scanInterval time.Duration) ([]listItem, error) {
	page := 1
	received := 0
	expected := -1
	seen := map[string]bool{}
	out := make([]listItem, 0, ListPageSize)
	for {
		c.CheckWait(ctx, path, scanInterval)
		payload := map[string]any{
			"path":     path,
			"page":     page,
			"per_page": ListPageSize,
			"refresh":  page == 1 && c.ShouldRefresh(ctx, path, useCache),
		}
		var response struct {
			Content []listItem `json:"content"`
			Total   *int       `json:"total"`
		}
		if err := c.post(ctx, "/api/fs/list", payload, &response); err != nil {
			return nil, err
		}
		entries := response.Content
		total := response.Total
		if page == 1 {
			if total == nil {
				expected = -1
			} else {
				expected = *total
			}
		}
		received += len(entries)
		if total != nil {
			// Never accept a partial listing: a full sync may delete files.
			if expected >= 0 && *total != expected {
				return nil, fmt.Errorf("%w: %s page %d", ErrIncompletePage, path, page)
			}
			if *total != expected || received > *total || (len(entries) == 0 && received < *total) {
				return nil, fmt.Errorf("%w: %s page %d", ErrIncompletePage, path, page)
			}
		}
		for _, item := range entries {
			if seen[item.Name] {
				return nil, fmt.Errorf("%w: %s page %d", ErrDuplicatePage, path, page)
			}
			seen[item.Name] = true
			out = append(out, item)
		}
		// Without a reported total only an empty page proves the end: some
		// servers cap the requested per_page to a smaller value. Short-circuiting
		// on a missing total would return the first page only, and a full sync
		// would then delete every file it never saw.
		if len(entries) == 0 || (total != nil && received == *total) {
			return out, nil
		}
		page++
	}
}

func (c *Client) detail(item listItem) Detail {
	entry := Detail{Name: item.Name, IsDir: item.IsDir}
	if !item.IsDir {
		size := item.Size
		entry.Size = &size
	}
	hash := strings.TrimSpace(string(item.HashInfo))
	if hash == "" || hash == "null" {
		hash = item.Hash
	}
	entry.Fingerprint = storage.FileFingerprint("alist", hash, firstNonEmpty(item.Modified, item.UpdatedAt))
	return entry
}

// FileListDetail returns the frozen fileListDetailApi shape.
func (c *Client) FileListDetail(ctx context.Context, path string, useCache int, scanInterval time.Duration, spec Matcher, rootPath string) (map[string]Detail, error) {
	rows, err := c.directoryEntries(ctx, path, useCache, scanInterval)
	if err != nil {
		return nil, err
	}
	result := make(map[string]Detail, len(rows))
	for _, item := range rows {
		detail := c.detail(item)
		key := detail.Name
		if detail.IsDir {
			key += "/"
		}
		result[key] = detail
	}
	if spec != nil && len(result) > 0 {
		root := rootPath
		if root == "" {
			root = path
		}
		base := strings.Trim(strings.TrimPrefix(path, root), "/")
		filtered := make(map[string]Detail, len(result))
		for key, detail := range result {
			candidate := key
			if base != "" {
				candidate = base + "/" + key
			}
			if spec.MatchFile(strings.Trim(candidate, "/")) {
				continue
			}
			filtered[key] = detail
		}
		result = filtered
	}
	return result, nil
}

// FileList returns the legacy name -> size (or empty object for a directory).
func (c *Client) FileList(ctx context.Context, path string, useCache int, scanInterval time.Duration, spec Matcher, rootPath string) (map[string]any, error) {
	details, err := c.FileListDetail(ctx, path, useCache, scanInterval, spec, rootPath)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(details))
	for key, detail := range details {
		if detail.IsDir {
			out[key] = map[string]any{}
			continue
		}
		out[key] = detail.Size
	}
	return out, nil
}

// FilePathList returns the child directories of path.
func (c *Client) FilePathList(ctx context.Context, path string) ([]PathRef, error) {
	rows, err := c.directoryEntries(ctx, path, 0, 0)
	if err != nil {
		return nil, err
	}
	out := make([]PathRef, 0, len(rows))
	for _, item := range rows {
		if item.IsDir {
			out = append(out, PathRef{Path: item.Name})
		}
	}
	return out, nil
}

// AllFileList walks a tree recursively (kept for the frozen call shape).
func (c *Client) AllFileList(ctx context.Context, path string, useCache int, scanInterval time.Duration, spec Matcher, rootPath string) (map[string]any, error) {
	if rootPath == "" {
		rootPath = path
	}
	result, err := c.FileList(ctx, path, useCache, scanInterval, spec, rootPath)
	if err != nil {
		return nil, err
	}
	for key := range result {
		if !strings.HasSuffix(key, "/") {
			continue
		}
		child, err := c.AllFileList(ctx, strings.TrimRight(path, "/")+"/"+strings.TrimSuffix(key, "/"), useCache, scanInterval, spec, rootPath)
		if err != nil {
			return nil, err
		}
		result[key] = child
	}
	return result, nil
}

// FileDetail resolves one file through /api/fs/get.
func (c *Client) FileDetail(ctx context.Context, directory, name string) (*Detail, error) {
	var item listItem
	if err := c.post(ctx, "/api/fs/get", map[string]any{
		"path": strings.TrimRight(directory, "/") + "/" + name,
	}, &item); err != nil {
		return nil, err
	}
	if item.Name != name || item.IsDir {
		return nil, nil
	}
	detail := c.detail(item)
	detail.IsDir = false
	return &detail, nil
}

// Mkdir creates one directory.
func (c *Client) Mkdir(ctx context.Context, path string, scanInterval time.Duration) error {
	c.CheckWait(ctx, path, scanInterval)
	return c.post(ctx, "/api/fs/mkdir", map[string]any{"path": path}, nil)
}

// DeleteFile removes names inside path.
func (c *Client) DeleteFile(ctx context.Context, path string, names []string, scanInterval time.Duration) error {
	c.CheckWait(ctx, path, scanInterval)
	return c.post(ctx, "/api/fs/remove", map[string]any{"names": names, "dir": path}, nil)
}

func (c *Client) taskFrom(data struct {
	Tasks []Task `json:"tasks"`
}) string {
	if len(data.Tasks) == 0 {
		return ""
	}
	return data.Tasks[0].ID
}

// CopyFile starts a server-side copy and returns its task id.
func (c *Client) CopyFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error) {
	var data struct {
		Tasks []Task `json:"tasks"`
	}
	if err := c.post(ctx, "/api/fs/copy", map[string]any{
		"src_dir":   sourceDir,
		"dst_dir":   destinationDir,
		"overwrite": true,
		"names":     []string{name},
	}, &data); err != nil {
		return "", err
	}
	return c.taskFrom(data), nil
}

// MoveFile starts a server-side move and returns its task id.
func (c *Client) MoveFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error) {
	var data struct {
		Tasks []Task `json:"tasks"`
	}
	if err := c.post(ctx, "/api/fs/move", map[string]any{
		"src_dir":   sourceDir,
		"dst_dir":   destinationDir,
		"overwrite": true,
		"names":     []string{name},
	}, &data); err != nil {
		return "", err
	}
	return c.taskFrom(data), nil
}

// TaskInfo returns one copy task.
func (c *Client) TaskInfo(ctx context.Context, taskID string) (Task, error) {
	var task Task
	err := c.postWithParams(ctx, "/api/admin/task/copy/info", url.Values{"tid": {taskID}}, &task)
	return task, err
}

// CopyTaskDone lists finished copy tasks.
func (c *Client) CopyTaskDone(ctx context.Context) ([]Task, error) {
	var tasks []Task
	err := c.get(ctx, "/api/admin/task/copy/done", nil, &tasks)
	return tasks, err
}

// CopyTaskUnDone lists unfinished copy tasks.
func (c *Client) CopyTaskUnDone(ctx context.Context) ([]Task, error) {
	var tasks []Task
	err := c.get(ctx, "/api/admin/task/copy/undone", nil, &tasks)
	return tasks, err
}

// CopyTaskRetry retries one copy task.
func (c *Client) CopyTaskRetry(ctx context.Context, taskID string) error {
	return c.postWithParams(ctx, "/api/admin/task/copy/retry", url.Values{"tid": {taskID}}, nil)
}

// CopyTaskClearSucceeded clears finished copy tasks.
func (c *Client) CopyTaskClearSucceeded(ctx context.Context) error {
	return c.post(ctx, "/api/admin/task/copy/clear_succeeded", nil, nil)
}

// CopyTaskDelete deletes one copy task.
func (c *Client) CopyTaskDelete(ctx context.Context, taskID string) error {
	return c.postWithParams(ctx, "/api/admin/task/copy/delete", url.Values{"tid": {taskID}}, nil)
}

// CopyTaskCancel cancels one copy task.
func (c *Client) CopyTaskCancel(ctx context.Context, taskID string) error {
	return c.postWithParams(ctx, "/api/admin/task/copy/cancel", url.Values{"tid": {taskID}}, nil)
}

func (c *Client) postWithParams(ctx context.Context, endpoint string, params url.Values, target any) error {
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	return c.post(ctx, endpoint, nil, target)
}

// UpdateAlistID records a different persisted id after an engine row is saved.
func (c *Client) UpdateAlistID(alistID int64) { c.AlistID = alistID }

// CheckExample documents the frozen query parameter used by task operations.
var _ = strconv.Itoa

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
