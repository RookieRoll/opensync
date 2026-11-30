package storage

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// sleepContext waits for delay or until the context ends.
func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return CheckCancel(ctx)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ErrCancelled
	case <-timer.C:
		return nil
	}
}

// request wraps requestOnce with the frozen retry policy: 429, 5xx and transport
// failures are retried with an exponential backoff (or Retry-After when larger);
// a definitive 4xx is returned immediately.
func (d *AliyunDriver) request(ctx context.Context, endpoint string, payload map[string]any, target any) error {
	attempts := d.maxAttempts
	if attempts < 1 {
		attempts = AliyunAttempts
	}
	base := d.retryBase
	if base <= 0 {
		base = AliyunRetryBase
	}
	var last error
	for attempt := 0; attempt < attempts; attempt++ {
		err := d.requestOnce(ctx, endpoint, payload, target)
		if err == nil {
			return nil
		}
		if errors.Is(err, ErrCancelled) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		retryAfter, retryable := aliyunRetryable(err)
		if !retryable {
			return err
		}
		last = err
		if attempt == attempts-1 {
			break
		}
		delay := base << attempt
		if retryAfter > delay {
			delay = retryAfter
		}
		if sleepErr := d.sleep(ctx, delay); sleepErr != nil {
			return sleepErr
		}
	}
	// Keep both the sentinel and the provider error reachable for callers.
	return fmt.Errorf("%w: %w", ErrAliyunUnavailable, last)
}

// aliyunRetryable reports whether an error is transient and how long the server
// asked the client to wait.
func aliyunRetryable(err error) (time.Duration, bool) {
	var apiErr *AliyunAPIError
	if errors.As(err, &apiErr) {
		if apiErr.Code == aliyunTransportCode {
			return 0, true
		}
		if apiErr.Status == 429 || (apiErr.Status >= 500 && apiErr.Status < 600) {
			return apiErr.RetryAfter, true
		}
		return 0, false
	}
	return 0, false
}

const aliyunTransportCode = "TransportError"

// Upload publishes one file. When rapid upload is enabled the whole content is
// spooled once to compute the frozen pre_hash (sha1 plus proof code); the server
// still decides, and a cloud-side hit is reported only when it confirms one.
// Otherwise the source streams straight into the frozen multipart bounds.
func (d *AliyunDriver) Upload(ctx context.Context, value string, source io.Reader, size *int64, progress Progress) (bool, error) {
	normalized, err := NormalizePath(value, false)
	if err != nil {
		return false, err
	}
	parent, name := SplitPath(normalized)
	if err := d.Mkdir(ctx, parent); err != nil {
		return false, err
	}
	parentID, err := d.folderID(ctx, parent)
	if err != nil {
		return false, err
	}
	driveID, err := d.drive(ctx)
	if err != nil {
		return false, err
	}
	existing, err := d.findNamed(ctx, parentID, name)
	if err != nil {
		return false, err
	}
	if existing != nil {
		if existing.Type == "folder" {
			return false, ErrIsDir
		}
		if err := d.request(ctx, "/adrive/v1.0/openFile/recyclebin/trash", map[string]any{
			"drive_id": driveID,
			"file_id":  existing.FileID,
		}, nil); err != nil {
			return false, err
		}
	}

	var spool *spooledSource
	defer func() {
		if spool != nil {
			spool.Close()
		}
	}()
	var preHash map[string]any
	rapidWanted := d.rapidUpload && (size == nil || *size >= d.rapidUploadMinBytes)
	// Multipart needs a length; rapid upload needs the whole content hash and a
	// random-access sample, so both spool the stream exactly once.
	if size == nil || rapidWanted {
		spool, err = d.spool(ctx, source, size)
		if err != nil {
			return false, err
		}
		source = spool.reader()
		total := spool.size
		size = &total
	}
	if rapidWanted && *size > 0 {
		token, tokenErr := d.token(ctx)
		if tokenErr != nil {
			return false, tokenErr
		}
		preHash, err = rapidProof(token, spool)
		if err != nil {
			return false, err
		}
	}
	total := *size
	partSize := d.partSize
	if partSize <= 0 {
		partSize = AliyunPartSize
	}
	maxParts := d.maxParts
	if maxParts <= 0 {
		maxParts = AliyunMaxParts
	}
	if required := int64((total + maxParts - 1) / maxParts); required > partSize {
		partSize = required
	}
	partCount := int((total + partSize - 1) / partSize)
	if partCount < 1 {
		partCount = 1
	}

	fileID, rapid, err := d.create(ctx, parentID, name, "file", total, partCount, preHash)
	if err != nil {
		return false, err
	}
	if rapid {
		// The create response already committed the file: no upload session to
		// complete, abort or retry.
		d.mutex.Lock()
		delete(d.uploads, fileID)
		d.mutex.Unlock()
		progress.report(1, 1)
		return true, nil
	}
	d.mutex.Lock()
	upload := d.uploads[fileID]
	d.mutex.Unlock()
	if upload == nil || upload.uploadID == "" {
		return false, errors.New("Aliyun did not return an upload ID")
	}
	urls := upload.urls
	if len(urls) != partCount {
		urls, err = d.getUploadParts(ctx, fileID, upload.uploadID, partCount)
		if err != nil {
			return false, err
		}
	}
	urlsAt := time.Now()
	refresh := func() (map[int]string, error) {
		refreshed, refreshErr := d.getUploadParts(ctx, fileID, upload.uploadID, partCount)
		if refreshErr == nil {
			urlsAt = time.Now()
		}
		return refreshed, refreshErr
	}
	buffer := make([]byte, 1024*1024)
	var done int64
	for index := 1; index <= partCount; index++ {
		if err := CheckCancel(ctx); err != nil {
			return false, err
		}
		if time.Since(urlsAt) > AliyunUploadURLTTL {
			urls, err = refresh()
			if err != nil {
				return false, err
			}
		}
		length := partSize
		if remaining := total - int64(index-1)*partSize; remaining < length {
			length = remaining
		}
		chunk := make([]byte, length)
		if _, err := io.ReadFull(source, chunk); err != nil {
			return false, errors.New("source stream ended before the expected file size")
		}
		if err := d.uploadPart(ctx, index, partCount, chunk, &urls, refresh); err != nil {
			return false, err
		}
		done += length
		// Reading the body is not an acknowledged cloud commit.
		if total > 0 {
			progress.report(done*99/100, total*99/100)
		}
	}
	if err := d.request(ctx, "/adrive/v1.0/openFile/complete", map[string]any{
		"drive_id":  driveID,
		"file_id":   fileID,
		"upload_id": upload.uploadID,
	}, nil); err != nil {
		return false, err
	}
	d.mutex.Lock()
	delete(d.uploads, fileID)
	d.mutex.Unlock()
	progress.report(1, 1)
	_ = buffer
	return false, nil
}

// uploadPart sends one part with the frozen per-part retry rules: 200/201/204
// and 409 count as uploaded, 401/403/404 refresh the URL list, 429/5xx back off.
func (d *AliyunDriver) uploadPart(ctx context.Context, partNumber, partCount int, body []byte, urls *map[int]string, refresh func() (map[int]string, error)) error {
	var lastError error
	for attempt := 0; attempt < AliyunPartAttempts; attempt++ {
		if err := CheckCancel(ctx); err != nil {
			return err
		}
		url := (*urls)[partNumber]
		if url == "" {
			refreshed, err := refresh()
			if err != nil {
				return err
			}
			*urls = refreshed
			url = (*urls)[partNumber]
			if url == "" {
				return fmt.Errorf("aliyun returned no upload URL for part %d/%d", partNumber, partCount)
			}
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		request.ContentLength = int64(len(body))
		request.Header.Set("Content-Type", "application/octet-stream")
		response, err := d.http.Do(request)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return ErrCancelled
			}
			lastError = fmt.Errorf("aliyun part upload failed after retries: part %d/%d, %v", partNumber, partCount, err)
			if attempt == AliyunPartAttempts-1 {
				return lastError
			}
			if err := d.sleep(ctx, d.partBackoff(attempt)); err != nil {
				return err
			}
			continue
		}
		retryAfter := parseRetryAfter(response.Header.Get("Retry-After"))
		response.Body.Close()
		switch {
		case response.StatusCode == 200 || response.StatusCode == 201 || response.StatusCode == 204 || response.StatusCode == 409:
			return nil
		case response.StatusCode == 401 || response.StatusCode == 403 || response.StatusCode == 404:
			lastError = fmt.Errorf("aliyun upload URL expired after retries: part %d/%d, status %d", partNumber, partCount, response.StatusCode)
			if attempt == AliyunPartAttempts-1 {
				return lastError
			}
			refreshed, refreshErr := refresh()
			if refreshErr != nil {
				return refreshErr
			}
			*urls = refreshed
			if err := d.sleep(ctx, d.partBackoff(attempt)); err != nil {
				return err
			}
			continue
		case response.StatusCode == 429 || (response.StatusCode >= 500 && response.StatusCode < 600):
			lastError = fmt.Errorf("aliyun part upload failed: part %d/%d, status %d", partNumber, partCount, response.StatusCode)
			if attempt == AliyunPartAttempts-1 {
				return lastError
			}
			delay := d.partBackoff(attempt)
			if retryAfter > delay {
				delay = retryAfter
			}
			if err := d.sleep(ctx, delay); err != nil {
				return err
			}
			continue
		default:
			return fmt.Errorf("aliyun part upload failed: part %d/%d, status %d", partNumber, partCount, response.StatusCode)
		}
	}
	return lastError
}

func (d *AliyunDriver) partBackoff(attempt int) time.Duration {
	base := d.retryBase
	if base <= 0 {
		base = AliyunRetryBase
	}
	return base << attempt
}

// getUploadParts refreshes every part URL, mirroring the frozen helper.
func (d *AliyunDriver) getUploadParts(ctx context.Context, fileID, uploadID string, partCount int) (map[int]string, error) {
	driveID, err := d.drive(ctx)
	if err != nil {
		return nil, err
	}
	parts := make([]map[string]any, 0, partCount)
	for index := 1; index <= partCount; index++ {
		parts = append(parts, map[string]any{"part_number": index})
	}
	var response struct {
		PartInfoList []struct {
			PartNumber int    `json:"part_number"`
			UploadURL  string `json:"upload_url"`
		} `json:"part_info_list"`
	}
	if err := d.request(ctx, "/adrive/v1.0/openFile/getUploadUrl", map[string]any{
		"drive_id":       driveID,
		"file_id":        fileID,
		"upload_id":      uploadID,
		"part_info_list": parts,
	}, &response); err != nil {
		return nil, err
	}
	if len(response.PartInfoList) != partCount {
		return nil, errors.New("Aliyun returned an incomplete part URL list")
	}
	urls := make(map[int]string, partCount)
	for _, part := range response.PartInfoList {
		urls[part.PartNumber] = part.UploadURL
	}
	return urls, nil
}

// rapidProof builds the frozen pre_hash: the whole-file sha1 plus an 8-byte
// sample at md5(access token)[:16] modulo the file size.
func rapidProof(token string, spool *spooledSource) (map[string]any, error) {
	if spool == nil || spool.size <= 0 {
		return nil, nil
	}
	digest := md5.Sum([]byte(token))
	offset := int64(binary.BigEndian.Uint64(digest[:8]) % uint64(spool.size))
	length := int64(8)
	if remaining := spool.size - offset; remaining < length {
		length = remaining
	}
	sample, err := spool.readAt(offset, length)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"content_hash":      spool.sum,
		"content_hash_name": "sha1",
		"proof_version":     "v1",
		"proof_code":        base64.StdEncoding.EncodeToString(sample),
	}, nil
}

// spooledSource keeps one stream on disk while hashing it, so rapid upload can
// sample a byte range and multipart upload can read the parts in order.
type spooledSource struct {
	file *os.File
	size int64
	sum  string
}

func (d *AliyunDriver) spool(ctx context.Context, source io.Reader, size *int64) (*spooledSource, error) {
	directory := d.spoolDir
	if directory == "" {
		directory = os.TempDir()
	}
	file, err := os.CreateTemp(directory, "taosync-aliyun-*")
	if err != nil {
		return nil, err
	}
	hasher := sha1.New()
	buffer := make([]byte, 1024*1024)
	var written int64
	for {
		if err := CheckCancel(ctx); err != nil {
			file.Close()
			os.Remove(file.Name())
			return nil, err
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			if _, writeErr := file.Write(buffer[:read]); writeErr != nil {
				file.Close()
				os.Remove(file.Name())
				return nil, writeErr
			}
			hasher.Write(buffer[:read])
			written += int64(read)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			file.Close()
			os.Remove(file.Name())
			return nil, readErr
		}
	}
	if size != nil && written != *size {
		file.Close()
		os.Remove(file.Name())
		return nil, errors.New("source stream ended before the expected file size")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		os.Remove(file.Name())
		return nil, err
	}
	return &spooledSource{file: file, size: written, sum: hex.EncodeToString(hasher.Sum(nil))}, nil
}

func (s *spooledSource) reader() io.Reader {
	return io.NewSectionReader(s.file, 0, s.size)
}

func (s *spooledSource) readAt(offset, length int64) ([]byte, error) {
	buffer := make([]byte, length)
	read, err := s.file.ReadAt(buffer, offset)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if int64(read) != length {
		return nil, errors.New("Aliyun proof sample was short")
	}
	return buffer, nil
}

func (s *spooledSource) Close() error {
	name := s.file.Name()
	s.file.Close()
	return os.Remove(name)
}

// RapidUploadEnabled reports whether this mount offers rapid upload at all.
func (d *AliyunDriver) RapidUploadEnabled() bool { return d.rapidUpload }

func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := time.ParseDuration(value + "s"); err == nil {
		return seconds
	}
	return 0
}
