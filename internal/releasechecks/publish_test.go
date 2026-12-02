package releasechecks_test

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"opensync/internal/objstore"
	"opensync/internal/releasechecks"
)

// retentionFake is the S3-compatible subset Publish needs: put, paginated list and
// batch delete, plus the ability to fail the first attempts of a given call so a
// partial failure can be observed. It runs in-process (httptest) because this
// machine's docker engine is remote: it cannot pull images and its ports are not
// reachable from the host, so a minio container is not an option.
type retentionFake struct {
	mu       sync.Mutex
	objects  map[string]string
	pageSize int
	failing  map[string]int
	failWith int
	deletes  []string
	puts     []string
}

func newRetentionFake() *retentionFake {
	return &retentionFake{objects: map[string]string{}, pageSize: 3, failing: map[string]int{}, failWith: http.StatusServiceUnavailable}
}

func (f *retentionFake) seed(key, stamp string) {
	f.objects[key] = stamp
}

func (f *retentionFake) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if !strings.HasPrefix(request.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=testkey/") {
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	f.mu.Lock()
	if remaining := f.failing[request.Method]; remaining > 0 {
		f.failing[request.Method] = remaining - 1
		f.mu.Unlock()
		writer.WriteHeader(f.failWith)
		fmt.Fprint(writer, "<Error><Code>Injected</Code></Error>")
		return
	}
	f.mu.Unlock()
	switch {
	case request.Method == http.MethodPut:
		body, _ := io.ReadAll(request.Body)
		decoded, err := url.PathUnescape(request.URL.Path)
		if err != nil {
			decoded = request.URL.Path
		}
		key := strings.TrimPrefix(decoded, "/bucket/")
		f.mu.Lock()
		f.objects[key] = "2026-11-30T00:00:00.000Z"
		f.puts = append(f.puts, key)
		f.mu.Unlock()
		writer.WriteHeader(http.StatusOK)
		_ = body
	case request.Method == http.MethodGet:
		f.list(writer, request)
	case request.Method == http.MethodPost:
		f.delete(writer, request)
	default:
		writer.WriteHeader(http.StatusNotImplemented)
	}
}

func (f *retentionFake) list(writer http.ResponseWriter, request *http.Request) {
	prefix := request.URL.Query().Get("prefix")
	start := 0
	if token := request.URL.Query().Get("continuation-token"); token != "" {
		fmt.Sscanf(token, "%d", &start)
	}
	f.mu.Lock()
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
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
		result.Contents = append(result.Contents, content{Key: key, LastModified: f.objects[key]})
	}
	if result.IsTruncated {
		result.NextContinuationToken = fmt.Sprint(end)
	}
	f.mu.Unlock()
	writer.Header().Set("Content-Type", "application/xml")
	xml.NewEncoder(writer).Encode(result)
}

func (f *retentionFake) delete(writer http.ResponseWriter, request *http.Request) {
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
		f.deletes = append(f.deletes, item.Key)
	}
	f.mu.Unlock()
	writer.WriteHeader(http.StatusOK)
}

func (f *retentionFake) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func newPublishClient(t *testing.T, server *httptest.Server) *objstore.Client {
	t.Helper()
	client, err := objstore.New(server.URL, "bucket", "testkey", "testsecret")
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	client.HTTPClient = server.Client()
	client.Sleep = func(time.Duration) {}
	return client
}

// TestSelectRetentionKeepsThreeStableAndTwoDev pins the published retention rule
// and the cleanup scope: only prefixes below the base prefix are candidates.
func TestSelectRetentionKeepsThreeStableAndTwoDev(t *testing.T) {
	objects := []objstore.Object{
		{Key: "taosync-release/v0.5.0/x.tar.gz", LastModified: "2026-11-01T00:00:00.000Z"},
		{Key: "taosync-release/v0.5.1/x.tar.gz", LastModified: "2026-11-10T00:00:00.000Z"},
		{Key: "taosync-release/v0.5.2/x.tar.gz", LastModified: "2026-11-20T00:00:00.000Z"},
		{Key: "taosync-release/v0.5.3/x.tar.gz", LastModified: "2026-11-25T00:00:00.000Z"},
		{Key: "taosync-release/v0.5.4/x.tar.gz", LastModified: "2026-11-28T00:00:00.000Z"},
		{Key: "taosync-release/dev/v0.5.5-dev1/x.tar.gz", LastModified: "2026-11-10T00:00:00.000Z"},
		{Key: "taosync-release/dev/v0.5.5-dev2/x.tar.gz", LastModified: "2026-11-20T00:00:00.000Z"},
		{Key: "taosync-release/dev/v0.5.5-dev3/x.tar.gz", LastModified: "2026-11-26T00:00:00.000Z"},
		// Outside the release prefix: another product's object must never be pruned.
		{Key: "other-product/v9.9.9/x.tar.gz", LastModified: "2026-11-26T00:00:00.000Z"},
		{Key: "taosync-release-notes/readme.txt", LastModified: "2026-11-26T00:00:00.000Z"},
	}
	state := releasechecks.SelectRetention(objects, "v0.5.4", 3, 2, releasechecks.BasePrefix)
	// Order follows the frozen script: oldest stable first, then dev.
	want := []string{"taosync-release/v0.5.1/", "taosync-release/v0.5.0/", "taosync-release/dev/v0.5.5-dev1/"}
	if strings.Join(state.Pruned, ",") != strings.Join(want, ",") {
		t.Fatalf("pruned = %v, want %v", state.Pruned, want)
	}
	wantPresent := []string{"v0.5.4", "v0.5.3", "v0.5.2", "v0.5.5-dev3", "v0.5.5-dev2"}
	if strings.Join(state.PresentVersions, ",") != strings.Join(wantPresent, ",") {
		t.Fatalf("present = %v, want %v", state.PresentVersions, wantPresent)
	}
}

// TestSelectRetentionProtectsTheCurrentVersion is the safety rule the design
// requires: even when newer releases already fill the window, the version being
// published is never pruned. (The frozen script could delete it.)
func TestSelectRetentionProtectsTheCurrentVersion(t *testing.T) {
	objects := []objstore.Object{
		{Key: "taosync-release/v0.6.0/x.tar.gz", LastModified: "2026-11-28T00:00:00.000Z"},
		{Key: "taosync-release/v0.6.1/x.tar.gz", LastModified: "2026-11-29T00:00:00.000Z"},
		{Key: "taosync-release/v0.6.2/x.tar.gz", LastModified: "2026-11-30T00:00:00.000Z"},
		{Key: "taosync-release/dev/v0.6.3-dev1/x.tar.gz", LastModified: "2026-11-30T00:00:00.000Z"},
		{Key: "taosync-release/dev/v0.6.3-dev2/x.tar.gz", LastModified: "2026-11-30T00:00:00.000Z"},
	}
	state := releasechecks.SelectRetention(objects, "v0.5.9", 3, 2, releasechecks.BasePrefix)
	for _, pruned := range state.Pruned {
		if pruned == "taosync-release/v0.5.9/" {
			t.Fatalf("pruned = %v: the current version must never be deleted", state.Pruned)
		}
	}
	if !strings.Contains(strings.Join(state.PresentVersions, ","), "v0.5.9") {
		t.Fatalf("present = %v, want the current version listed", state.PresentVersions)
	}
	// A backlog of dev builds must not evict the dev build being published either.
	devState := releasechecks.SelectRetention(objects, "v0.6.3-dev0", 3, 2, releasechecks.BasePrefix)
	for _, pruned := range devState.Pruned {
		if pruned == "taosync-release/dev/v0.6.3-dev0/" {
			t.Fatalf("pruned = %v: the current dev version must never be deleted", devState.Pruned)
		}
	}

	// An empty listing still protects the version being published.
	empty := releasechecks.SelectRetention(nil, "v0.7.0", 3, 2, releasechecks.BasePrefix)
	if len(empty.Pruned) != 0 || strings.Join(empty.PresentVersions, ",") != "v0.7.0" {
		t.Fatalf("empty listing gave %+v", empty)
	}
}

// TestTargetPrefixLayout keeps stable and dev releases on their historical paths.
func TestTargetPrefixLayout(t *testing.T) {
	cases := map[string]string{
		"v0.5.2":            "taosync-release/v0.5.2/",
		"v0.5.3-dev1":       "taosync-release/dev/v0.5.3-dev1/",
		"v1.0.0-pre-build0": "taosync-release/dev/v1.0.0-pre-build0/",
	}
	for version, want := range cases {
		got, err := releasechecks.TargetPrefix(version, releasechecks.BasePrefix)
		if err != nil {
			t.Fatalf("%s: %v", version, err)
		}
		if got != want {
			t.Errorf("%s prefix = %q, want %q", version, got, want)
		}
	}
	for _, hostile := range []string{"", "dev", "DEV", "../escape", "v1/../../etc", "v 1"} {
		if _, err := releasechecks.TargetPrefix(hostile, releasechecks.BasePrefix); err == nil {
			t.Errorf("hostile version %q accepted", hostile)
		}
	}
}

// TestPublishUploadsPrunesAndWritesTheReceipt runs the whole publish against the
// fake store, including a partial failure that the client has to retry.
func TestPublishUploadsPrunesAndWritesTheReceipt(t *testing.T) {
	fake := newRetentionFake()
	for index := 0; index < 4; index++ {
		version := fmt.Sprintf("v0.5.%d", index)
		fake.seed("taosync-release/"+version+"/taoSync-"+version+"-linux-amd64.tar.gz", "2026-11-0"+fmt.Sprint(index+1)+"T00:00:00.000Z")
	}
	fake.seed("taosync-release/dev/v0.5.4-dev1/x.tar.gz", "2026-11-10T00:00:00.000Z")
	fake.seed("taosync-release/dev/v0.5.4-dev2/x.tar.gz", "2026-11-20T00:00:00.000Z")
	// The first listing attempt fails: the retry must hide it from the caller.
	fake.failing[http.MethodGet] = 1
	server := httptest.NewTLSServer(fake)
	defer server.Close()
	client := newPublishClient(t, server)

	dist := t.TempDir()
	for _, name := range []string{"taoSync-v0.5.4-linux-amd64.tar.gz", "taoSync-checksums.txt"} {
		if err := os.WriteFile(filepath.Join(dist, name), []byte("payload "+name), 0o666); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	receipt := filepath.Join(t.TempDir(), "receipt-r2.json")
	result, err := releasechecks.Publish(context.Background(), releasechecks.PublishOptions{
		DistDir:     dist,
		Version:     "v0.5.4",
		Client:      client,
		BasePrefix:  releasechecks.BasePrefix,
		KeepStable:  releasechecks.KeepStable,
		KeepDev:     releasechecks.KeepDev,
		ReceiptPath: receipt,
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if result.Prefix != "taosync-release/v0.5.4/" {
		t.Fatalf("prefix = %q", result.Prefix)
	}
	// v0.5.0 and v0.5.1 fall out of the three-stable window, both dev builds are
	// inside the two-dev window, and v0.5.4 stays because it was just published.
	want := []string{"taosync-release/v0.5.1/", "taosync-release/v0.5.0/"}
	if strings.Join(result.Pruned, ",") != strings.Join(want, ",") {
		t.Fatalf("pruned = %v, want %v", result.Pruned, want)
	}
	remaining := strings.Join(fake.keys(), "\n")
	for _, keep := range []string{
		"taosync-release/v0.5.4/taoSync-checksums.txt",
		"taosync-release/v0.5.2/",
		"taosync-release/v0.5.3/",
		"taosync-release/dev/v0.5.4-dev1/",
		"taosync-release/dev/v0.5.4-dev2/",
	} {
		if !strings.Contains(remaining, keep) {
			t.Errorf("%q was removed; remaining:\n%s", keep, remaining)
		}
	}
	for _, gone := range []string{"taosync-release/v0.5.0/", "taosync-release/v0.5.1/"} {
		if strings.Contains(remaining, gone) {
			t.Errorf("%q survived pruning; remaining:\n%s", gone, remaining)
		}
	}

	raw, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatalf("receipt: %v", err)
	}
	var document struct {
		Source          string   `json:"source"`
		Version         string   `json:"version"`
		PresentVersions []string `json:"presentVersions"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("receipt is not JSON: %v", err)
	}
	if document.Source != "r2" || document.Version != "v0.5.4" {
		t.Fatalf("receipt = %+v", document)
	}
	wantPresent := map[string]bool{"v0.5.4": true, "v0.5.3": true, "v0.5.2": true, "v0.5.4-dev2": true, "v0.5.4-dev1": true}
	for _, version := range document.PresentVersions {
		if !wantPresent[version] {
			t.Errorf("receipt lists %q, which was pruned", version)
		}
		delete(wantPresent, version)
	}
	if len(wantPresent) != 0 {
		t.Fatalf("receipt is missing %v", wantPresent)
	}
}

// TestPublishFailsWhenUploadsKeepFailing proves a broken mirror cannot silently
// report success: after the retries are exhausted the publish returns an error
// and no receipt is written.
func TestPublishFailsWhenUploadsKeepFailing(t *testing.T) {
	fake := newRetentionFake()
	fake.failing[http.MethodPut] = objstore.MaxAttempts + 1
	server := httptest.NewTLSServer(fake)
	defer server.Close()
	client := newPublishClient(t, server)
	dist := t.TempDir()
	if err := os.WriteFile(filepath.Join(dist, "taoSync-v0.5.4-linux-amd64.tar.gz"), []byte("payload"), 0o666); err != nil {
		t.Fatalf("write: %v", err)
	}
	receipt := filepath.Join(t.TempDir(), "receipt-r2.json")
	_, err := releasechecks.Publish(context.Background(), releasechecks.PublishOptions{
		DistDir:     dist,
		Version:     "v0.5.4",
		Client:      client,
		BasePrefix:  releasechecks.BasePrefix,
		KeepStable:  releasechecks.KeepStable,
		KeepDev:     releasechecks.KeepDev,
		ReceiptPath: receipt,
	})
	if err == nil {
		t.Fatal("publish reported success while every upload failed")
	}
	if _, statErr := os.Stat(receipt); statErr == nil {
		t.Fatal("a failed publish wrote a receipt")
	}
}

// TestPublishRejectsAnEmptyDistDirectory keeps an empty artifact download from
// wiping the release prefix.
func TestPublishRejectsAnEmptyDistDirectory(t *testing.T) {
	server := httptest.NewTLSServer(newRetentionFake())
	defer server.Close()
	client := newPublishClient(t, server)
	for _, dist := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		if _, err := releasechecks.Publish(context.Background(), releasechecks.PublishOptions{
			DistDir:    dist,
			Version:    "v0.5.4",
			Client:     client,
			BasePrefix: releasechecks.BasePrefix,
			KeepStable: releasechecks.KeepStable,
			KeepDev:    releasechecks.KeepDev,
		}); err == nil {
			t.Fatalf("publish accepted %q", dist)
		}
	}
}
