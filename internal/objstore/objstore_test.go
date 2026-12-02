package objstore_test

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"opensync/internal/objstore"
)

// fakeS3 is an in-process S3-compatible endpoint: it implements the calls the
// release tooling makes (paginated ListObjectsV2, PutObject, DeleteObjects) and
// can be told to fail a request with a retryable or fatal status. A container
// minio is deliberately avoided: this machine's docker is a remote engine that
// cannot pull images and whose ports are unreachable from the Windows host.
type fakeS3 struct {
	mu       sync.Mutex
	objects  map[string]fakeObject
	pageSize int
	failures []failure
	requests []string
}

type fakeObject struct {
	body     string
	modified string
}

type failure struct {
	method string
	status int
}

func newFakeS3() *fakeS3 {
	return &fakeS3{objects: map[string]fakeObject{}, pageSize: 2}
}

func (f *fakeS3) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, request.Method+" "+request.URL.Path)
	f.mu.Unlock()
	if !strings.HasPrefix(request.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=testkey/") {
		writer.WriteHeader(http.StatusForbidden)
		fmt.Fprint(writer, "<Error><Code>AccessDenied</Code></Error>")
		return
	}
	f.mu.Lock()
	var injected failure
	if len(f.failures) > 0 && f.failures[0].method == request.Method {
		injected = f.failures[0]
		f.failures = f.failures[1:]
	}
	f.mu.Unlock()
	if injected.status != 0 {
		writer.WriteHeader(injected.status)
		fmt.Fprint(writer, "<Error><Code>Injected</Code></Error>")
		return
	}
	switch {
	case request.Method == http.MethodPut:
		body, _ := io.ReadAll(request.Body)
		f.mu.Lock()
		f.objects[stripBucket(unescapePath(request.URL.Path))] = fakeObject{body: string(body), modified: "2026-11-30T00:00:00.000Z"}
		f.mu.Unlock()
		writer.WriteHeader(http.StatusOK)
	case request.Method == http.MethodGet && request.URL.Query().Get("list-type") == "2":
		f.list(writer, request)
	case request.Method == http.MethodPost && request.URL.Query().Has("delete"):
		f.delete(writer, request)
	default:
		writer.WriteHeader(http.StatusNotImplemented)
	}
}

func (f *fakeS3) list(writer http.ResponseWriter, request *http.Request) {
	f.mu.Lock()
	prefix := request.URL.Query().Get("prefix")
	token := request.URL.Query().Get("continuation-token")
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	start := 0
	if token != "" {
		fmt.Sscanf(token, "%d", &start)
	}
	end := min(start+f.pageSize, len(keys))
	page := keys[start:end]
	type content struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
	}
	result := struct {
		XMLName               xml.Name  `xml:"ListBucketResult"`
		IsTruncated           bool      `xml:"IsTruncated"`
		NextContinuationToken string    `xml:"NextContinuationToken"`
		Contents              []content `xml:"Contents"`
	}{IsTruncated: end < len(keys)}
	for _, key := range page {
		result.Contents = append(result.Contents, content{Key: key, LastModified: f.objects[key].modified})
	}
	if result.IsTruncated {
		result.NextContinuationToken = fmt.Sprint(end)
	}
	f.mu.Unlock()
	writer.Header().Set("Content-Type", "application/xml")
	xml.NewEncoder(writer).Encode(result)
}

func (f *fakeS3) delete(writer http.ResponseWriter, request *http.Request) {
	raw, _ := io.ReadAll(request.Body)
	var payload struct {
		Objects []struct {
			Key string `xml:"Key"`
		} `xml:"Object"`
	}
	xml.Unmarshal(raw, &payload)
	f.mu.Lock()
	for _, item := range payload.Objects {
		delete(f.objects, item.Key)
	}
	f.mu.Unlock()
	writer.WriteHeader(http.StatusOK)
}

// unescapePath decodes the percent-encoding the client applies to key segments.
func unescapePath(path string) string {
	decoded, err := url.PathUnescape(path)
	if err != nil {
		return path
	}
	return decoded
}

// stripBucket turns a request path into the bare object key the bucket holds.
func stripBucket(path string) string {
	return strings.TrimPrefix(path, "/bucket/")
}

func (f *fakeS3) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func newTestClient(t *testing.T, server *httptest.Server) *objstore.Client {
	t.Helper()
	client, err := objstore.New(server.URL, "bucket", "testkey", "testsecret")
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	client.Sleep = func(time.Duration) {}
	return client
}

// TestPutListAndDelete covers the three calls the R2 publish makes, including a
// listing larger than one page so continuation tokens are exercised.
func TestPutListAndDelete(t *testing.T) {
	fake := newFakeS3()
	server := httptest.NewTLSServer(fake)
	defer server.Close()
	client := newTestClient(t, server)
	client.HTTPClient = server.Client()
	ctx := context.Background()

	for index := 0; index < 5; index++ {
		key := fmt.Sprintf("taosync-release/v0.5.%d/taoSync-v0.5.%d-linux-amd64.tar.gz", index, index)
		if err := client.PutObject(ctx, key, strings.NewReader("payload"), 7, "public, max-age=3600"); err != nil {
			t.Fatalf("put %s: %v", key, err)
		}
	}
	objects, err := client.ListObjects(ctx, "taosync-release/")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(objects) != 5 {
		t.Fatalf("listed %d objects, want 5 (pages of %d)", len(objects), fake.pageSize)
	}
	if objects[0].LastModified == "" {
		t.Fatalf("listing lost LastModified")
	}

	if err := client.DeleteObjects(ctx, []string{objects[0].Key}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if remaining := fake.snapshot(); len(remaining) != 4 {
		t.Fatalf("after delete: %v", remaining)
	}

	if err := client.DeletePrefix(ctx, "taosync-release/v0.5.1/"); err != nil {
		t.Fatalf("delete prefix: %v", err)
	}
	if got := fake.snapshot(); len(got) != 3 {
		t.Fatalf("after prefix delete: %v", got)
	}
}

// TestRetriesTransientFailuresThenSucceeds pins the retry contract: 500 and 429
// are retried, and the publish still completes.
func TestRetriesTransientFailuresThenSucceeds(t *testing.T) {
	fake := newFakeS3()
	fake.failures = []failure{{method: http.MethodGet, status: http.StatusInternalServerError},
		{method: http.MethodGet, status: http.StatusTooManyRequests}}
	server := httptest.NewTLSServer(fake)
	defer server.Close()
	client := newTestClient(t, server)
	client.HTTPClient = server.Client()

	objects, err := client.ListObjects(context.Background(), "taosync-release/")
	if err != nil {
		t.Fatalf("list after transient failures: %v", err)
	}
	if len(objects) != 0 {
		t.Fatalf("objects = %v, want none", objects)
	}
	if len(fake.requests) < 3 {
		t.Fatalf("requests = %d, want at least 3 (two failures plus the retry)", len(fake.requests))
	}
}

// TestFatalFailureStopsWithoutRetrying keeps a bad credential from turning into a
// retry storm: a 403 is reported at once.
func TestFatalFailureStopsWithoutRetrying(t *testing.T) {
	fake := newFakeS3()
	server := httptest.NewTLSServer(fake)
	defer server.Close()
	client := newTestClient(t, server)
	client.HTTPClient = server.Client()
	client.AccessKeyID = "wrong"
	_, err := client.ListObjects(context.Background(), "taosync-release/")
	if err == nil {
		t.Fatal("listing with a wrong signing key succeeded")
	}
	if len(fake.requests) != 1 {
		t.Fatalf("requests = %d, want 1: a 403 must not be retried", len(fake.requests))
	}
}

// TestCredentialsAndEndpointAreValidated keeps a misconfigured workflow from
// reaching the network at all.
func TestCredentialsAndEndpointAreValidated(t *testing.T) {
	cases := []struct{ endpoint, bucket, key, secret string }{
		{"http://127.0.0.1:9000", "bucket", "key", "secret"},
		{"https://example.invalid", "", "key", "secret"},
		{"https://example.invalid", "bucket", "", "secret"},
		{"https://example.invalid", "bucket", "key", ""},
	}
	for _, testCase := range cases {
		if _, err := objstore.New(testCase.endpoint, testCase.bucket, testCase.key, testCase.secret); err == nil {
			t.Errorf("accepted endpoint=%q bucket=%q key=%q secret=%q",
				testCase.endpoint, testCase.bucket, testCase.key, testCase.secret)
		}
	}
}
