package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Aliyun defaults from the frozen driver.
const (
	AliyunAPIURL    = "https://openapi.alipan.com"
	aliyunListLimit = 100
	// AliyunPartSize and AliyunMaxParts are the frozen multipart bounds: a file
	// is split into 20 MiB parts unless that would exceed 10000 parts.
	AliyunPartSize = 20 << 20
	AliyunMaxParts = 10000
	// AliyunAttempts is the frozen retry budget (attempt 0..3).
	AliyunAttempts  = 4
	AliyunRetryBase = time.Second
	// AliyunPartAttempts bounds one part's upload attempts.
	AliyunPartAttempts = 3
	// AliyunUploadURLTTL is how long a part URL list stays usable.
	AliyunUploadURLTTL = 45 * time.Minute
)

// ErrAliyunUnavailable reports a transient Aliyun failure that outlived every
// retry attempt, so the caller can distinguish it from a definitive 4xx.
var ErrAliyunUnavailable = errors.New("aliyun api unavailable")

// AliyunSession is the token pair a caller persists after a refresh. The storage
// layer never writes configuration itself.
type AliyunSession struct {
	AccessToken  string
	RefreshToken string
}

// AliyunTokenStore persists refreshed tokens for the next process start.
type AliyunTokenStore interface {
	SaveAliyunSession(ctx context.Context, session AliyunSession) error
}

// AliyunRefresher replaces the default OAuth refresh call, so a deployment that
// proxies token exchange keeps its own endpoint.
type AliyunRefresher func(ctx context.Context, clientID, clientSecret, refreshToken string) (AliyunSession, error)

// AliyunAPIError is a provider error with its stable code.
type AliyunAPIError struct {
	Code    string
	Message string
	Status  int
	// RetryAfter is the server's Retry-After hint for a transient failure.
	RetryAfter time.Duration
}

func (e *AliyunAPIError) Error() string {
	if e.Code != "" {
		return "aliyun " + e.Code + ": " + e.Message
	}
	return e.Message
}

type pendingUpload struct {
	uploadID string
	urls     map[int]string
}

// AliyunDriver addresses one Aliyun Drive folder through the open API.
type AliyunDriver struct {
	apiURL       string
	oauthURL     string
	clientID     string
	clientSecret string
	driveType    string
	driveID      string
	rootFolderID string
	http         *http.Client
	store        AliyunTokenStore
	refresher    AliyunRefresher

	// partSize and maxParts mirror the frozen multipart bounds; tests lower
	// them so the boundaries are exercised without huge files.
	partSize            int64
	maxParts            int64
	rapidUpload         bool
	rapidUploadMinBytes int64
	spoolDir            string
	maxAttempts         int
	retryBase           time.Duration
	sleep               func(ctx context.Context, delay time.Duration) error

	mutex        sync.Mutex
	accessToken  string
	refreshToken string
	folders      map[string]string
	uploads      map[string]*pendingUpload
}

// NewAliyunDriver opens an Aliyun Drive mount. A nil store keeps refreshed
// tokens in memory only.
func NewAliyunDriver(config Config, store AliyunTokenStore) (*AliyunDriver, error) {
	apiURL := strings.TrimRight(config.String("api_url"), "/")
	if apiURL == "" {
		apiURL = AliyunAPIURL
	}
	oauthURL := config.String("oauth_url")
	if oauthURL == "" {
		oauthURL = apiURL + "/oauth/access_token"
	}
	root := strings.TrimSpace(config.String("root_folder_id"))
	if root == "" {
		root = "root"
	}
	driver := &AliyunDriver{
		apiURL:              apiURL,
		oauthURL:            oauthURL,
		clientID:            config.String("client_id"),
		clientSecret:        config.String("client_secret"),
		driveType:           config.String("drive_type"),
		driveID:             config.String("drive_id"),
		rootFolderID:        root,
		http:                &http.Client{Timeout: 120 * time.Second},
		store:               store,
		accessToken:         config.String("access_token"),
		refreshToken:        config.String("refresh_token"),
		folders:             map[string]string{"/": root},
		uploads:             map[string]*pendingUpload{},
		partSize:            config.Int64(AliyunPartSize, "part_size"),
		maxParts:            config.Int64(AliyunMaxParts, "max_parts"),
		rapidUpload:         config.Bool("rapid_upload"),
		rapidUploadMinBytes: config.Int64(0, "rapid_upload_min_bytes"),
		spoolDir:            config.String("spool_dir"),
		maxAttempts:         config.PositiveInt(AliyunAttempts, "retry_attempts"),
		retryBase:           time.Duration(config.PositiveInt(int(AliyunRetryBase/time.Millisecond), "retry_base_ms")) * time.Millisecond,
		sleep:               sleepContext,
	}
	if driver.partSize <= 0 {
		driver.partSize = AliyunPartSize
	}
	if driver.maxParts <= 0 {
		driver.maxParts = AliyunMaxParts
	}
	if driver.driveType == "" {
		driver.driveType = "resource"
	}
	if driver.refreshToken == "" && driver.accessToken == "" {
		return nil, errors.New("aliyun refresh_token or access_token is required")
	}
	return driver, nil
}

// SetRefresher installs a custom token exchange.
func (d *AliyunDriver) SetRefresher(refresher AliyunRefresher) { d.refresher = refresher }

// SetHTTPClient replaces the HTTP client (tests use an isolated stand-in).
func (d *AliyunDriver) SetHTTPClient(client *http.Client) { d.http = client }

// Type reports the driver type stored on the mount.
func (d *AliyunDriver) Type() string { return "aliyun" }

// Capabilities reports range support and native relocate.
func (d *AliyunDriver) Capabilities() Capabilities {
	return Capabilities{SupportsRandomRead: true, NativeRelocate: true}
}

// requestOnce issues one attempt; request adds the frozen retry policy.
func (d *AliyunDriver) requestOnce(ctx context.Context, endpoint string, payload map[string]any, target any) error {
	if err := CheckCancel(ctx); err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	token, err := d.token(ctx)
	if err != nil {
		return err
	}
	response, err := d.post(ctx, endpoint, body, token)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return &AliyunAPIError{Code: aliyunTransportCode, Message: err.Error()}
	}
	defer response.Body.Close()
	retryAfter := parseRetryAfter(response.Header.Get("Retry-After"))
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return err
	}
	var envelope map[string]any
	_ = json.Unmarshal(raw, &envelope)
	code := stringValue(envelope["code"])
	if response.StatusCode == http.StatusUnauthorized || isTokenError(code) {
		if refreshErr := d.refresh(ctx, token); refreshErr != nil {
			return refreshErr
		}
		return d.requestOnce(ctx, endpoint, payload, target)
	}
	if response.StatusCode >= 400 || code != "" {
		return &AliyunAPIError{
			Code:       code,
			Message:    errorMessage(envelope, raw),
			Status:     response.StatusCode,
			RetryAfter: retryAfter,
		}
	}
	if target == nil {
		return nil
	}
	return json.Unmarshal(raw, target)
}

func (d *AliyunDriver) post(ctx context.Context, endpoint string, body []byte, token string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, d.apiURL+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	return d.http.Do(request)
}

func (d *AliyunDriver) token(ctx context.Context) (string, error) {
	d.mutex.Lock()
	access := d.accessToken
	d.mutex.Unlock()
	if access != "" {
		return access, nil
	}
	if err := d.refresh(ctx, ""); err != nil {
		return "", err
	}
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if d.accessToken == "" {
		return "", errors.New("aliyun has no access token")
	}
	return d.accessToken, nil
}

func (d *AliyunDriver) refresh(ctx context.Context, invalid string) error {
	d.mutex.Lock()
	current := d.accessToken
	refreshToken := d.refreshToken
	clientID := d.clientID
	clientSecret := d.clientSecret
	refresher := d.refresher
	d.mutex.Unlock()
	if invalid == "" && current != "" {
		return nil
	}
	if refreshToken == "" {
		return errors.New("aliyun access token expired and no refresh_token is stored")
	}
	var session AliyunSession
	if refresher != nil {
		refreshed, err := refresher(ctx, clientID, clientSecret, refreshToken)
		if err != nil {
			return err
		}
		session = refreshed
	} else {
		payload, err := json.Marshal(map[string]string{
			"client_id":     clientID,
			"client_secret": clientSecret,
			"grant_type":    "refresh_token",
			"refresh_token": refreshToken,
		})
		if err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, d.oauthURL, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := d.http.Do(request)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if err != nil {
			return err
		}
		if response.StatusCode >= 400 {
			return &AliyunAPIError{Message: errorMessage(nil, raw), Status: response.StatusCode}
		}
		var decoded struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			Code         string `json:"code"`
			Message      string `json:"message"`
		}
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return err
		}
		if decoded.Code != "" {
			return &AliyunAPIError{Code: decoded.Code, Message: decoded.Message}
		}
		session = AliyunSession{AccessToken: decoded.AccessToken, RefreshToken: decoded.RefreshToken}
	}
	if session.AccessToken == "" {
		return errors.New("aliyun refresh returned no access token")
	}
	if session.RefreshToken == "" {
		session.RefreshToken = refreshToken
	}
	d.mutex.Lock()
	d.accessToken = session.AccessToken
	d.refreshToken = session.RefreshToken
	store := d.store
	d.mutex.Unlock()
	if store != nil {
		return store.SaveAliyunSession(ctx, session)
	}
	return nil
}

func (d *AliyunDriver) drive(ctx context.Context) (string, error) {
	d.mutex.Lock()
	driveID := d.driveID
	d.mutex.Unlock()
	if driveID != "" {
		return driveID, nil
	}
	var info struct {
		ResourceDriveID string `json:"resource_drive_id"`
		BackupDriveID   string `json:"backup_drive_id"`
		DefaultDriveID  string `json:"default_drive_id"`
	}
	if err := d.request(ctx, "/adrive/v1.0/user/getDriveInfo", map[string]any{}, &info); err != nil {
		return "", err
	}
	driveID = info.DefaultDriveID
	if d.driveType == "backup" && info.BackupDriveID != "" {
		driveID = info.BackupDriveID
	} else if d.driveType == "resource" && info.ResourceDriveID != "" {
		driveID = info.ResourceDriveID
	}
	if driveID == "" {
		return "", errors.New("aliyun did not return a drive id")
	}
	d.mutex.Lock()
	d.driveID = driveID
	d.mutex.Unlock()
	return driveID, nil
}

type aliyunItem struct {
	FileID          string `json:"file_id"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	Size            int64  `json:"size"`
	UpdatedAt       string `json:"updated_at"`
	CreatedAt       string `json:"created_at"`
	ContentHash     string `json:"content_hash"`
	ContentHashName string `json:"content_hash_name"`
}

func (d *AliyunDriver) listID(ctx context.Context, parentID string) ([]aliyunItem, error) {
	driveID, err := d.drive(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]aliyunItem, 0, aliyunListLimit)
	marker := ""
	for {
		if err := CheckCancel(ctx); err != nil {
			return nil, err
		}
		payload := map[string]any{
			"drive_id":        driveID,
			"parent_file_id":  parentID,
			"limit":           aliyunListLimit,
			"order_by":        "name",
			"order_direction": "ASC",
			"fields":          "*",
		}
		if marker != "" {
			payload["marker"] = marker
		}
		var page struct {
			Items      []aliyunItem `json:"items"`
			NextMarker string       `json:"next_marker"`
		}
		if err := d.request(ctx, "/adrive/v1.0/openFile/list", payload, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextMarker == "" || len(page.Items) == 0 {
			return out, nil
		}
		if page.NextMarker == marker {
			// A marker that does not advance would page forever; refuse instead of
			// hanging a sync that is holding the source snapshot open.
			return nil, fmt.Errorf("aliyun list did not advance the marker for %s", parentID)
		}
		marker = page.NextMarker
	}
}

func (d *AliyunDriver) findNamed(ctx context.Context, parentID, name string) (*aliyunItem, error) {
	items, err := d.listID(ctx, parentID)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.Name == name {
			found := item
			return &found, nil
		}
	}
	return nil, nil
}

func (d *AliyunDriver) resolve(ctx context.Context, value string, allowRoot bool) (*aliyunItem, error) {
	normalized, err := NormalizePath(value, allowRoot)
	if err != nil {
		return nil, err
	}
	if normalized == "/" {
		return &aliyunItem{FileID: d.rootFolderID, Type: "folder"}, nil
	}
	parentID := d.rootFolderID
	current := "/"
	parts := strings.Split(strings.Trim(normalized, "/"), "/")
	for index, part := range parts {
		cachedKey := path.Join(current, part)
		d.mutex.Lock()
		cachedID, cached := d.folders[cachedKey]
		d.mutex.Unlock()
		if cached {
			if index == len(parts)-1 {
				item, err := d.itemByID(ctx, cachedID)
				if err == nil && item != nil {
					return item, nil
				}
			} else {
				parentID = cachedID
				current = cachedKey
				continue
			}
		}
		item, err := d.findNamed(ctx, parentID, part)
		if err != nil {
			return nil, err
		}
		if item == nil {
			return nil, errorf("%w: %s", fs.ErrNotExist, value)
		}
		if item.Type == "folder" {
			d.mutex.Lock()
			d.folders[cachedKey] = item.FileID
			d.mutex.Unlock()
		}
		if index == len(parts)-1 {
			return item, nil
		}
		parentID = item.FileID
		current = cachedKey
	}
	return nil, errorf("%w: %s", fs.ErrNotExist, value)
}

func (d *AliyunDriver) itemByID(ctx context.Context, fileID string) (*aliyunItem, error) {
	driveID, err := d.drive(ctx)
	if err != nil {
		return nil, err
	}
	var item aliyunItem
	if err := d.request(ctx, "/adrive/v1.0/openFile/get", map[string]any{
		"drive_id": driveID,
		"file_id":  fileID,
	}, &item); err != nil {
		return nil, err
	}
	if item.FileID == "" {
		return nil, nil
	}
	return &item, nil
}

// CachedFolderIdentity returns identity learned during a listing without I/O.
func (d *AliyunDriver) CachedFolderIdentity(value string) (string, string) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if d.driveID == "" {
		return "", ""
	}
	folder := d.folders[path.Clean("/"+value)]
	if path.Clean("/"+value) == "/" {
		folder = d.rootFolderID
	}
	return d.apiURL + "|" + d.driveID, folder
}

// List returns one folder.
func (d *AliyunDriver) List(ctx context.Context, value string, details bool) ([]Entry, error) {
	item, err := d.resolve(ctx, value, true)
	if err != nil {
		return nil, err
	}
	if item.Type != "folder" {
		return nil, ErrNotDir
	}
	rows, err := d.listID(ctx, item.FileID)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(rows))
	for _, row := range rows {
		out = append(out, aliyunEntry(row, details))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

var sha1Pattern = regexp.MustCompile("^[0-9a-fA-F]{40}$")

func aliyunEntry(item aliyunItem, details bool) Entry {
	isDir := item.Type == "folder"
	entry := Entry{Name: item.Name, IsDir: isDir}
	if !isDir {
		size := item.Size
		entry.Size = &size
	}
	if details {
		if parsed, err := time.Parse(time.RFC3339, firstNonEmpty(item.UpdatedAt, item.CreatedAt)); err == nil {
			entry.ModifiedAt = &parsed
		}
		if parsed, err := time.Parse(time.RFC3339, item.CreatedAt); err == nil {
			entry.CreatedAt = &parsed
		}
		if strings.EqualFold(item.ContentHashName, "sha1") && sha1Pattern.MatchString(item.ContentHash) {
			entry.SHA1 = strings.ToLower(item.ContentHash)
			entry.ContentHashes = ContentHashes(map[string]string{"sha1": item.ContentHash})
		}
		entry.Fingerprint = FileFingerprint("aliyun", item.FileID, item.UpdatedAt, item.ContentHash)
	}
	return entry
}

// Mkdir creates the folder chain.
func (d *AliyunDriver) Mkdir(ctx context.Context, value string) error {
	normalized, err := NormalizePath(value, true)
	if err != nil {
		return err
	}
	parentID := d.rootFolderID
	current := "/"
	for _, part := range strings.Split(strings.Trim(normalized, "/"), "/") {
		if part == "" {
			continue
		}
		existing, err := d.findNamed(ctx, parentID, part)
		if err != nil {
			return err
		}
		key := path.Join(current, part)
		if existing != nil {
			if existing.Type != "folder" {
				return ErrNotDir
			}
			parentID = existing.FileID
			current = key
			d.mutex.Lock()
			d.folders[key] = existing.FileID
			d.mutex.Unlock()
			continue
		}
		created, _, err := d.create(ctx, parentID, part, "folder", 0, 0, nil)
		if err != nil {
			return err
		}
		parentID = created
		current = key
		d.mutex.Lock()
		d.folders[key] = created
		d.mutex.Unlock()
	}
	return nil
}

// create registers one folder or file. partCount > 0 requests upload URLs for
// that many parts; preHash carries the optional rapid-upload proof.
func (d *AliyunDriver) create(ctx context.Context, parentID, name, kind string, size int64, partCount int, preHash map[string]any) (string, bool, error) {
	driveID, err := d.drive(ctx)
	if err != nil {
		return "", false, err
	}
	payload := map[string]any{
		"drive_id":        driveID,
		"parent_file_id":  parentID,
		"name":            name,
		"type":            kind,
		"check_name_mode": "refuse",
	}
	if kind != "folder" {
		payload["size"] = size
		parts := make([]map[string]any, 0, partCount)
		for index := 1; index <= partCount; index++ {
			parts = append(parts, map[string]any{"part_number": index})
		}
		payload["part_info_list"] = parts
	}
	var created struct {
		FileID       string `json:"file_id"`
		UploadID     string `json:"upload_id"`
		RapidUpload  bool   `json:"rapid_upload"`
		PartInfoList []struct {
			PartNumber int    `json:"part_number"`
			UploadURL  string `json:"upload_url"`
		} `json:"part_info_list"`
	}
	for key, value := range preHash {
		payload[key] = value
	}
	if err := d.request(ctx, "/adrive/v1.0/openFile/create", payload, &created); err != nil {
		var apiErr *AliyunAPIError
		if errors.As(err, &apiErr) && isExistsError(apiErr.Code) {
			existing, findErr := d.findNamed(ctx, parentID, name)
			if findErr != nil {
				return "", false, findErr
			}
			if existing != nil {
				return existing.FileID, false, nil
			}
		}
		return "", false, err
	}
	if created.UploadID != "" {
		upload := &pendingUpload{uploadID: created.UploadID, urls: map[int]string{}}
		for _, part := range created.PartInfoList {
			if part.UploadURL != "" {
				upload.urls[part.PartNumber] = part.UploadURL
			}
		}
		d.mutex.Lock()
		d.uploads[created.FileID] = upload
		d.mutex.Unlock()
	}
	return created.FileID, created.RapidUpload, nil
}

// Delete moves one entry to the recycle bin.
func (d *AliyunDriver) Delete(ctx context.Context, value string) error {
	item, err := d.resolve(ctx, value, false)
	if err != nil {
		return err
	}
	driveID, err := d.drive(ctx)
	if err != nil {
		return err
	}
	if err := d.request(ctx, "/adrive/v1.0/openFile/recyclebin/trash", map[string]any{
		"drive_id": driveID,
		"file_id":  item.FileID,
	}, nil); err != nil {
		return err
	}
	d.forgetFolders(value)
	return nil
}

// Download streams one file through a signed download URL.
func (d *AliyunDriver) Download(ctx context.Context, value string, target io.Writer, progress Progress) error {
	item, err := d.resolve(ctx, value, false)
	if err != nil {
		return err
	}
	if item.Type == "folder" {
		return ErrIsDir
	}
	request, err := d.downloadRequest(ctx, item.FileID, 0, 0)
	if err != nil {
		return err
	}
	response, err := d.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		return errorf("aliyun download failed with status %d", response.StatusCode)
	}
	total := item.Size
	buffer := make([]byte, 1024*1024)
	var done int64
	for {
		if err := CheckCancel(ctx); err != nil {
			return err
		}
		read, readErr := response.Body.Read(buffer)
		if read > 0 {
			if _, writeErr := target.Write(buffer[:read]); writeErr != nil {
				return writeErr
			}
			done += int64(read)
			progress.report(done, total)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if total > 0 && done != total {
		return errors.New("Aliyun download ended before the expected file size")
	}
	return nil
}

func (d *AliyunDriver) downloadRequest(ctx context.Context, fileID string, offset, length int64) (*http.Request, error) {
	driveID, err := d.drive(ctx)
	if err != nil {
		return nil, err
	}
	var signed struct {
		URL string `json:"url"`
	}
	if err := d.request(ctx, "/adrive/v1.0/openFile/getDownloadUrl", map[string]any{
		"drive_id":   driveID,
		"file_id":    fileID,
		"expire_sec": 14400,
	}, &signed); err != nil {
		return nil, err
	}
	if signed.URL == "" {
		return nil, errors.New("Aliyun did not return a download URL")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, signed.URL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept-Encoding", "identity")
	if length > 0 {
		request.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-"+strconv.FormatInt(offset+length-1, 10))
	}
	return request, nil
}

// ReadRange returns length bytes at offset through a ranged download.
func (d *AliyunDriver) ReadRange(ctx context.Context, value string, offset, length int64) ([]byte, error) {
	if err := CheckCancel(ctx); err != nil {
		return nil, err
	}
	item, err := d.resolve(ctx, value, false)
	if err != nil {
		return nil, err
	}
	request, err := d.downloadRequest(ctx, item.FileID, offset, length)
	if err != nil {
		return nil, err
	}
	response, err := d.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusPartialContent && !(offset == 0 && response.StatusCode == http.StatusOK) {
		return nil, errorf("aliyun range download failed with status %d", response.StatusCode)
	}
	buffer := make([]byte, length)
	read, err := io.ReadFull(response.Body, buffer)
	if err != nil && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	if int64(read) != length {
		return nil, errors.New("aliyun range download returned a short body")
	}
	return buffer, CheckCancel(ctx)
}

// FileMetadata describes one file.
func (d *AliyunDriver) FileMetadata(ctx context.Context, value string) (Entry, error) {
	item, err := d.resolve(ctx, value, false)
	if err != nil {
		return Entry{}, err
	}
	if item.Type == "folder" {
		return Entry{}, ErrIsDir
	}
	return aliyunEntry(*item, true), nil
}

// EntryKind probes one component.
func (d *AliyunDriver) EntryKind(ctx context.Context, value string) (Kind, error) {
	item, err := d.resolve(ctx, value, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return KindMissing, nil
		}
		return KindMissing, err
	}
	if item.Type == "folder" {
		return KindDir, nil
	}
	return KindFile, nil
}

// copyWithinDrive uses the cloud copy endpoint for a new, same-name file.
// Other drives, renames and replacement uploads retain the stream path.
func (d *AliyunDriver) copyWithinDrive(ctx context.Context, src string, dst *AliyunDriver, target string, progress Progress) (bool, error) {
	src, err := NormalizePath(src, false)
	if err != nil {
		return false, err
	}
	target, err = NormalizePath(target, false)
	if err != nil {
		return false, err
	}
	_, sourceName := SplitPath(src)
	parent, name := SplitPath(target)
	sourceDrive, err := d.drive(ctx)
	if err != nil {
		return false, err
	}
	targetDrive, err := dst.drive(ctx)
	if err != nil || sourceDrive != targetDrive || sourceName != name {
		return false, err
	}
	source, err := d.resolve(ctx, src, false)
	if err != nil {
		return false, err
	}
	if source.Type == "folder" {
		return false, ErrIsDir
	}
	if err := dst.Mkdir(ctx, parent); err != nil {
		return false, err
	}
	parentID, err := dst.folderID(ctx, parent)
	if err != nil {
		return false, err
	}
	existing, err := dst.findNamed(ctx, parentID, name)
	if err != nil {
		return false, err
	}
	if existing != nil {
		if existing.Type == "folder" {
			return false, ErrIsDir
		}
		if existing.FileID != source.FileID {
			return false, nil
		}
		if d != dst || src != target {
			return false, errors.New("source and destination identify the same Aliyun file")
		}
	} else {
		var copied aliyunItem
		if err := d.request(ctx, "/adrive/v1.0/openFile/copy", map[string]any{
			"drive_id": sourceDrive, "file_id": source.FileID,
			"to_parent_file_id": parentID, "auto_rename": false,
		}, &copied); err != nil {
			return false, err
		}
		if copied.FileID == "" {
			return false, errors.New("Aliyun did not return the copied file ID")
		}
	}
	if progress != nil {
		progress(1)
	}
	return true, nil
}

// Move relocates one file inside the same drive.
func (d *AliyunDriver) Move(ctx context.Context, sourcePath, destinationPath string, size *int64, progress Progress) error {
	source, err := d.resolve(ctx, sourcePath, false)
	if err != nil {
		return err
	}
	sourceParent, sourceName := SplitPath(sourcePath)
	parent, name := SplitPath(destinationPath)
	if sourceParent == parent && sourceName == name {
		// Already there: the frozen driver returns the entry without writing.
		if progress != nil {
			progress(1)
		}
		return nil
	}
	if err := d.Mkdir(ctx, parent); err != nil {
		return err
	}
	parentID, err := d.folderID(ctx, parent)
	if err != nil {
		return err
	}
	driveID, err := d.drive(ctx)
	if err != nil {
		return err
	}
	if sourceParent == parent {
		// A rename inside one directory is openFile/update, exactly as frozen does.
		if err := d.request(ctx, "/adrive/v1.0/openFile/update", map[string]any{
			"drive_id":        driveID,
			"file_id":         source.FileID,
			"name":            name,
			"check_name_mode": "refuse",
		}, nil); err != nil {
			return err
		}
	} else if err := d.request(ctx, "/adrive/v1.0/openFile/move", map[string]any{
		// One request carries the new name: a cloud move must never silently
		// replace an existing target, so the name check is part of the same call.
		"drive_id":          driveID,
		"file_id":           source.FileID,
		"to_parent_file_id": parentID,
		"new_name":          name,
		"check_name_mode":   "refuse",
	}, nil); err != nil {
		return err
	}
	if progress != nil {
		progress(1)
	}
	return nil
}

// Rename changes one file's name in place.
func (d *AliyunDriver) Rename(ctx context.Context, value, name string) error {
	item, err := d.resolve(ctx, value, false)
	if err != nil {
		return err
	}
	if err := ValidateName(name); err != nil {
		return err
	}
	driveID, err := d.drive(ctx)
	if err != nil {
		return err
	}
	// check_name_mode=refuse matches the frozen driver: a rename must never create
	// a duplicate name, and the Aliyun default is to allow one.
	return d.request(ctx, "/adrive/v1.0/openFile/update", map[string]any{
		"drive_id":        driveID,
		"file_id":         item.FileID,
		"name":            name,
		"check_name_mode": "refuse",
	}, nil)
}

func (d *AliyunDriver) folderID(ctx context.Context, value string) (string, error) {
	if value == "/" {
		return d.rootFolderID, nil
	}
	item, err := d.resolve(ctx, value, false)
	if err != nil {
		return "", err
	}
	if item.Type != "folder" {
		return "", ErrNotDir
	}
	return item.FileID, nil
}

func (d *AliyunDriver) forgetFolders(value string) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	delete(d.folders, value)
	for cached := range d.folders {
		if cached == "/" {
			continue
		}
		if strings.HasPrefix(cached, value+"/") {
			delete(d.folders, cached)
		}
	}
}

func isTokenError(code string) bool {
	switch code {
	case "AccessTokenInvalid", "AccessTokenExpired", "I400JD":
		return true
	}
	return false
}

func isExistsError(code string) bool {
	switch code {
	case "FileAlreadyExists", "PreconditionFailed", "AlreadyExists":
		return true
	}
	return strings.Contains(strings.ToLower(code), "exist")
}

func errorMessage(envelope map[string]any, raw []byte) string {
	if envelope != nil {
		if message := stringValue(envelope["message"]); message != "" {
			return message
		}
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > 200 {
		text = text[:200]
	}
	return text
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
