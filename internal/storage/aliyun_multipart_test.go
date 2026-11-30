package storage

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// aliyunHarness reproduces the frozen open API surface closely enough to test
// retries, multipart boundaries, part URL refresh and rapid upload.
type aliyunHarness struct {
	mutex sync.Mutex

	items   map[string]*aliyunHarnessItem
	parts   map[string]map[int][]byte
	creates []map[string]any
	putParts []int
	putSizes []int
	completeCount int
	refreshCount  int
	requests []string

	statusPlan map[string][]int
	partStatus map[int][]int
	rapid      bool
	nextID     int
	server     *httptest.Server
}

type aliyunHarnessItem struct {
	ID     string
	Name   string
	Type   string
	Parent string
	Data   []byte
}

func newAliyunHarness(t *testing.T) *aliyunHarness {
	t.Helper()
	harness := &aliyunHarness{
		items:      map[string]*aliyunHarnessItem{"root": {ID: "root", Type: "folder"}},
		parts:      map[string]map[int][]byte{},
		statusPlan: map[string][]int{},
		partStatus: map[int][]int{},
	}
	harness.server = httptest.NewServer(http.HandlerFunc(harness.handle))
	t.Cleanup(harness.server.Close)
	return harness
}

func (h *aliyunHarness) next() string {
	h.nextID++
	return "id-" + strconv.Itoa(h.nextID)
}

func (h *aliyunHarness) status(name string) int {
	plan := h.statusPlan[name]
	if len(plan) == 0 {
		return 0
	}
	h.statusPlan[name] = plan[1:]
	return plan[0]
}

func (h *aliyunHarness) write(writer http.ResponseWriter, status int, payload any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(payload)
}

func (h *aliyunHarness) handle(writer http.ResponseWriter, request *http.Request) {
	path := request.URL.Path
	h.mutex.Lock()
	h.requests = append(h.requests, request.Method+" "+path)
	h.mutex.Unlock()

	if strings.HasPrefix(path, "/upload/") {
		h.handlePart(writer, request, strings.TrimPrefix(path, "/upload/"))
		return
	}
	if strings.HasPrefix(path, "/download/") {
		h.mutex.Lock()
		item := h.items[strings.TrimPrefix(path, "/download/")]
		h.mutex.Unlock()
		if item == nil {
			writer.WriteHeader(404)
			return
		}
		writer.Write(item.Data)
		return
	}
	if request.Header.Get("Authorization") != "Bearer good-token" {
		h.write(writer, 401, map[string]any{"code": "AccessTokenExpired", "message": "expired"})
		return
	}
	body := map[string]any{}
	raw, _ := io.ReadAll(request.Body)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	switch path {
	case "/adrive/v1.0/user/getDriveInfo":
		h.write(writer, 200, map[string]any{"resource_drive_id": "drive-1"})
	case "/adrive/v1.0/openFile/list":
		if status := h.status("list"); status != 0 {
			h.write(writer, status, map[string]any{"code": "Throttled", "message": "slow down"})
			return
		}
		parent := harnessString(body["parent_file_id"])
		items := []map[string]any{}
		h.mutex.Lock()
		for _, item := range h.items {
			if item.Parent == parent && item.ID != "root" {
				items = append(items, map[string]any{
					"file_id": item.ID, "name": item.Name, "type": item.Type, "size": len(item.Data),
					"updated_at": "2024-01-01T00:00:00Z",
				})
			}
		}
		h.mutex.Unlock()
		h.write(writer, 200, map[string]any{"items": items, "next_marker": ""})
	case "/adrive/v1.0/openFile/create":
		h.handleCreate(writer, body)
	case "/adrive/v1.0/openFile/getUploadUrl":
		h.handleRefresh(writer, body)
	case "/adrive/v1.0/openFile/complete":
		h.handleComplete(writer, body)
	case "/adrive/v1.0/openFile/recyclebin/trash":
		h.mutex.Lock()
		delete(h.items, harnessString(body["file_id"]))
		h.mutex.Unlock()
		h.write(writer, 200, map[string]any{})
	case "/adrive/v1.0/openFile/getDownloadUrl":
		h.write(writer, 200, map[string]any{"url": h.server.URL + "/download/" + harnessString(body["file_id"])})
	case "/adrive/v1.0/openFile/get":
		h.mutex.Lock()
		item := h.items[harnessString(body["file_id"])]
		h.mutex.Unlock()
		if item == nil {
			h.write(writer, 404, map[string]any{"code": "NotFound"})
			return
		}
		h.write(writer, 200, map[string]any{"file_id": item.ID, "name": item.Name, "type": item.Type, "size": len(item.Data)})
	default:
		h.write(writer, 404, map[string]any{"code": "NotFound", "message": path})
	}
}

func (h *aliyunHarness) handleCreate(writer http.ResponseWriter, body map[string]any) {
	if status := h.status("create"); status != 0 {
		h.write(writer, status, map[string]any{"code": "ServiceUnavailable", "message": "busy"})
		return
	}
	h.mutex.Lock()
	h.creates = append(h.creates, body)
	h.mutex.Unlock()
	kind := harnessString(body["type"])
	name := harnessString(body["name"])
	parent := harnessString(body["parent_file_id"])
	if kind == "folder" {
		h.mutex.Lock()
		id := h.next()
		h.items[id] = &aliyunHarnessItem{ID: id, Name: name, Type: "folder", Parent: parent}
		h.mutex.Unlock()
		h.write(writer, 200, map[string]any{"file_id": id})
		return
	}
	h.mutex.Lock()
	id := h.next()
	item := &aliyunHarnessItem{ID: id, Name: name, Type: "file", Parent: parent}
	h.items[id] = item
	uploadID := "upload-" + id
	h.parts[uploadID] = map[int][]byte{}
	requested := 1
	if list, ok := body["part_info_list"].([]any); ok && len(list) > 0 {
		requested = len(list)
	}
	h.mutex.Unlock()
	response := map[string]any{"file_id": id, "upload_id": uploadID, "rapid_upload": false}
	if h.rapid && body["content_hash"] != nil {
		response["rapid_upload"] = true
		h.mutex.Lock()
		delete(h.parts, uploadID)
		h.mutex.Unlock()
		h.write(writer, 200, response)
		return
	}
	parts := make([]map[string]any, 0, requested)
	for index := 1; index <= requested; index++ {
		parts = append(parts, map[string]any{
			"part_number": index,
			"upload_url":  fmt.Sprintf("%s/upload/%s/%d", h.server.URL, uploadID, index),
		})
	}
	response["part_info_list"] = parts
	h.write(writer, 200, response)
}

func (h *aliyunHarness) handleRefresh(writer http.ResponseWriter, body map[string]any) {
	h.mutex.Lock()
	h.refreshCount++
	h.mutex.Unlock()
	uploadID := harnessString(body["upload_id"])
	requested, _ := body["part_info_list"].([]any)
	parts := make([]map[string]any, 0, len(requested))
	for index := 1; index <= len(requested); index++ {
		parts = append(parts, map[string]any{
			"part_number": index,
			"upload_url":  fmt.Sprintf("%s/upload/%s/%d", h.server.URL, uploadID, index),
		})
	}
	h.write(writer, 200, map[string]any{"part_info_list": parts})
}

func (h *aliyunHarness) handleComplete(writer http.ResponseWriter, body map[string]any) {
	fileID := harnessString(body["file_id"])
	uploadID := harnessString(body["upload_id"])
	h.mutex.Lock()
	h.completeCount++
	stored := h.parts[uploadID]
	order := make([]int, 0, len(stored))
	for part := range stored {
		order = append(order, part)
	}
	sort.Ints(order)
	merged := []byte{}
	for _, part := range order {
		merged = append(merged, stored[part]...)
	}
	if item := h.items[fileID]; item != nil {
		item.Data = merged
	}
	h.mutex.Unlock()
	h.write(writer, 200, map[string]any{"file_id": fileID})
}

func (h *aliyunHarness) handlePart(writer http.ResponseWriter, request *http.Request, suffix string) {
	segments := strings.Split(suffix, "/")
	if len(segments) != 2 {
		writer.WriteHeader(400)
		return
	}
	uploadID := segments[0]
	partNumber, _ := strconv.Atoi(segments[1])
	data, _ := io.ReadAll(request.Body)
	h.mutex.Lock()
	h.putParts = append(h.putParts, partNumber)
	h.putSizes = append(h.putSizes, len(data))
	plan := h.partStatus[partNumber]
	status := 0
	if len(plan) > 0 {
		status = plan[0]
		h.partStatus[partNumber] = plan[1:]
	}
	if status == 0 {
		if h.parts[uploadID] == nil {
			h.parts[uploadID] = map[int][]byte{}
		}
		h.parts[uploadID][partNumber] = data
	}
	h.mutex.Unlock()
	if status != 0 {
		writer.WriteHeader(status)
		return
	}
	writer.WriteHeader(200)
}

func harnessString(value any) string {
	text, _ := value.(string)
	return text
}

func newAliyunForHarness(t *testing.T, harness *aliyunHarness, extra Config) (*AliyunDriver, *[]time.Duration) {
	t.Helper()
	config := Config{
		"api_url": harness.server.URL, "access_token": "good-token", "root_folder_id": "root",
		"retry_attempts": 4, "retry_base_ms": 1,
	}
	for key, value := range extra {
		config[key] = value
	}
	driver, err := NewAliyunDriver(config, nil)
	if err != nil {
		t.Fatalf("aliyun driver: %v", err)
	}
	driver.SetHTTPClient(harness.server.Client())
	sleeps := []time.Duration{}
	driver.sleep = func(ctx context.Context, delay time.Duration) error {
		sleeps = append(sleeps, delay)
		return ctx.Err()
	}
	return driver, &sleeps
}

func TestAliyunRetriesTransientFailures(t *testing.T) {
	harness := newAliyunHarness(t)
	harness.statusPlan["list"] = []int{429, 503}
	driver, sleeps := newAliyunForHarness(t, harness, nil)
	if _, err := driver.List(context.Background(), "/", false); err != nil {
		t.Fatalf("list after transient failures: %v", err)
	}
	if len(*sleeps) != 2 {
		t.Fatalf("sleeps = %v, want two backoffs", *sleeps)
	}
	if (*sleeps)[0] != time.Millisecond || (*sleeps)[1] != 2*time.Millisecond {
		t.Fatalf("backoff sequence = %v, want 1ms then 2ms", *sleeps)
	}
	lists := 0
	for _, call := range harness.requests {
		if strings.HasSuffix(call, "/openFile/list") {
			lists++
		}
	}
	if lists != 3 {
		t.Fatalf("list attempts = %d, want 3", lists)
	}
}

func TestAliyunExhaustsRetriesOnPersistentFailure(t *testing.T) {
	harness := newAliyunHarness(t)
	harness.statusPlan["list"] = []int{500, 500, 500, 500, 500}
	driver, sleeps := newAliyunForHarness(t, harness, nil)
	_, err := driver.List(context.Background(), "/", false)
	if !errors.Is(err, ErrAliyunUnavailable) {
		t.Fatalf("persistent failure error = %v", err)
	}
	var apiErr *AliyunAPIError
	if !errors.As(err, &apiErr) || apiErr.Status != 500 {
		t.Fatalf("wrapped error = %v", err)
	}
	if len(*sleeps) != 3 {
		t.Fatalf("sleeps = %v, want 3 backoffs", *sleeps)
	}
	if (*sleeps)[2] != 4*time.Millisecond {
		t.Fatalf("third backoff = %v, want 4ms", (*sleeps)[2])
	}
}

func TestAliyunDoesNotRetryDefinitiveErrors(t *testing.T) {
	harness := newAliyunHarness(t)
	harness.statusPlan["list"] = []int{400}
	driver, sleeps := newAliyunForHarness(t, harness, nil)
	_, err := driver.List(context.Background(), "/", false)
	if err == nil || errors.Is(err, ErrAliyunUnavailable) {
		t.Fatalf("definitive error = %v", err)
	}
	if len(*sleeps) != 0 {
		t.Fatalf("definitive error must not sleep: %v", *sleeps)
	}
}

func TestAliyunMultipartBoundaries(t *testing.T) {
	harness := newAliyunHarness(t)
	driver, _ := newAliyunForHarness(t, harness, Config{"part_size": 1000})
	payload := bytes.Repeat([]byte("m"), 2500)
	size := int64(len(payload))
	rapid, err := driver.Upload(context.Background(), "/file.bin", bytes.NewReader(payload), &size, nil)
	if err != nil || rapid {
		t.Fatalf("upload = %v, %v", rapid, err)
	}
	if len(harness.creates) != 1 {
		t.Fatalf("create calls = %d", len(harness.creates))
	}
	requested, _ := harness.creates[0]["part_info_list"].([]any)
	if len(requested) != 3 {
		t.Fatalf("create requested %d parts, want 3", len(requested))
	}
	if got := harness.putSizes; len(got) != 3 || got[0] != 1000 || got[1] != 1000 || got[2] != 500 {
		t.Fatalf("part sizes = %v, want [1000 1000 500]", got)
	}
	if got := harness.putParts; len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("part numbers = %v", got)
	}
	if harness.completeCount != 1 {
		t.Fatalf("complete calls = %d", harness.completeCount)
	}
	if harness.refreshCount != 0 {
		t.Fatalf("unexpected URL refresh: %d", harness.refreshCount)
	}
	var stored []byte
	for _, item := range harness.items {
		if item.Name == "file.bin" {
			stored = item.Data
		}
	}
	if !bytes.Equal(stored, payload) {
		t.Fatalf("merged object = %d bytes, want %d", len(stored), len(payload))
	}
	var downloaded bytes.Buffer
	if err := driver.Download(context.Background(), "/file.bin", &downloaded, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(downloaded.Bytes(), payload) {
		t.Fatal("download mismatch")
	}
}

func TestAliyunPartRetryAndURLRefresh(t *testing.T) {
	harness := newAliyunHarness(t)
	harness.partStatus[1] = []int{500}
	harness.partStatus[2] = []int{403}
	driver, sleeps := newAliyunForHarness(t, harness, Config{"part_size": 1000})
	payload := bytes.Repeat([]byte("r"), 2500)
	size := int64(len(payload))
	if _, err := driver.Upload(context.Background(), "/retry.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("upload with transient part failures: %v", err)
	}
	if len(*sleeps) != 2 {
		t.Fatalf("part backoffs = %v, want 2", *sleeps)
	}
	if harness.refreshCount == 0 {
		t.Fatal("403 must refresh the part URL list")
	}
	if len(harness.putParts) != 5 {
		t.Fatalf("part attempts = %v, want 5 (3 parts + 2 retries)", harness.putParts)
	}
	if harness.completeCount != 1 {
		t.Fatalf("complete calls = %d", harness.completeCount)
	}
}

func TestAliyunRapidUploadSendsFrozenProof(t *testing.T) {
	harness := newAliyunHarness(t)
	harness.rapid = true
	driver, _ := newAliyunForHarness(t, harness, Config{"rapid_upload": true})
	if !driver.RapidUploadEnabled() {
		t.Fatal("rapid upload must report enabled")
	}
	payload := bytes.Repeat([]byte("p"), 4096)
	size := int64(len(payload))
	rapid, err := driver.Upload(context.Background(), "/rapid.bin", bytes.NewReader(payload), &size, nil)
	if err != nil || !rapid {
		t.Fatalf("rapid upload = %v, %v", rapid, err)
	}
	if len(harness.creates) != 1 {
		t.Fatalf("create calls = %d", len(harness.creates))
	}
	create := harness.creates[0]
	wantHash := sha1.Sum(payload)
	if create["content_hash"] != hex.EncodeToString(wantHash[:]) {
		t.Fatalf("content_hash = %v", create["content_hash"])
	}
	if create["content_hash_name"] != "sha1" || create["proof_version"] != "v1" {
		t.Fatalf("proof metadata = %v %v", create["content_hash_name"], create["proof_version"])
	}
	digest := md5.Sum([]byte("good-token"))
	offset := int64(binary.BigEndian.Uint64(digest[:8]) % uint64(len(payload)))
	wantProof := base64.StdEncoding.EncodeToString(payload[offset : offset+8])
	if create["proof_code"] != wantProof {
		t.Fatalf("proof_code = %v, want %v", create["proof_code"], wantProof)
	}
	if len(harness.putParts) != 0 || harness.completeCount != 0 {
		t.Fatalf("a confirmed rapid upload must not upload parts (parts=%v completes=%d)", harness.putParts, harness.completeCount)
	}
	if _, err := driver.Upload(context.Background(), "/rapid2.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("second rapid upload: %v", err)
	}
}

func TestAliyunRapidUploadDisabledSendsNoProof(t *testing.T) {
	harness := newAliyunHarness(t)
	harness.rapid = true
	driver, _ := newAliyunForHarness(t, harness, nil)
	if driver.RapidUploadEnabled() {
		t.Fatal("rapid upload must be off by default")
	}
	payload := bytes.Repeat([]byte("n"), 1024)
	size := int64(len(payload))
	if _, err := driver.Upload(context.Background(), "/plain.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if len(harness.creates) != 1 {
		t.Fatalf("create calls = %d", len(harness.creates))
	}
	if _, ok := harness.creates[0]["content_hash"]; ok {
		t.Fatal("rapid upload was not requested, so no pre_hash may be sent")
	}
	if len(harness.putParts) == 0 {
		t.Fatal("the multipart path must run")
	}
}

func TestAliyunUnknownSizeSpoolsOnce(t *testing.T) {
	harness := newAliyunHarness(t)
	driver, _ := newAliyunForHarness(t, harness, Config{"part_size": 1000})
	payload := bytes.Repeat([]byte("u"), 2500)
	if _, err := driver.Upload(context.Background(), "/unknown.bin", bytes.NewReader(payload), nil, nil); err != nil {
		t.Fatalf("upload without a declared size: %v", err)
	}
	if got := harness.putSizes; len(got) != 3 || got[2] != 500 {
		t.Fatalf("part sizes = %v", got)
	}
	var stored []byte
	for _, item := range harness.items {
		if item.Name == "unknown.bin" {
			stored = item.Data
		}
	}
	if !bytes.Equal(stored, payload) {
		t.Fatal("spooled multipart content mismatch")
	}
}
