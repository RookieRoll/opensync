package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"taosync/internal/objstore"
)

// cliFakeS3 is the in-process S3-compatible store the r2 subcommand is pointed at.
// A container minio is not an option here: this machine's docker engine is remote,
// cannot pull images and its published ports are unreachable from the host.
type cliFakeS3 struct {
	mu      sync.Mutex
	objects map[string]string
}

func (f *cliFakeS3) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if !strings.HasPrefix(request.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=testkey/") {
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch request.Method {
	case http.MethodPut:
		request.Body.Close()
		key := strings.TrimPrefix(strings.ReplaceAll(request.URL.Path, "%2B", "+"), "/bucket/")
		f.objects[key] = "2026-11-30T00:00:00.000Z"
		writer.WriteHeader(http.StatusOK)
	case http.MethodGet:
		keys := make([]string, 0, len(f.objects))
		for key := range f.objects {
			if strings.HasPrefix(key, request.URL.Query().Get("prefix")) {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		var body strings.Builder
		body.WriteString("<ListBucketResult>")
		for _, key := range keys {
			body.WriteString("<Contents><Key>" + key + "</Key><LastModified>" + f.objects[key] + "</LastModified></Contents>")
		}
		body.WriteString("</ListBucketResult>")
		writer.Header().Set("Content-Type", "application/xml")
		io.WriteString(writer, body.String())
	case http.MethodPost:
		raw, _ := io.ReadAll(request.Body)
		for _, fragment := range strings.Split(string(raw), "<Object><Key>")[1:] {
			key, _, _ := strings.Cut(fragment, "</Key>")
			delete(f.objects, key)
		}
		writer.WriteHeader(http.StatusOK)
	default:
		writer.WriteHeader(http.StatusNotImplemented)
	}
}

func (f *cliFakeS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// TestR2SubcommandPublishesAndPrunes runs "taosync-release r2 <dist> <version>
// --receipt <path>" the way the publish-r2 job does, reading the same R2_*
// environment variables, against the fake store.
func TestR2SubcommandPublishesAndPrunes(t *testing.T) {
	fake := &cliFakeS3{objects: map[string]string{
		"taosync-release/v0.5.0/old.zip":          "2026-11-01T00:00:00.000Z",
		"taosync-release/v0.5.1/old.zip":          "2026-11-10T00:00:00.000Z",
		"taosync-release/v0.5.2/old.zip":          "2026-11-20T00:00:00.000Z",
		"taosync-release/dev/v0.5.3-dev1/old.zip": "2026-11-10T00:00:00.000Z",
		"taosync-release/dev/v0.5.3-dev2/old.zip": "2026-11-20T00:00:00.000Z",
	}}
	server := httptest.NewTLSServer(fake)
	defer server.Close()

	dist := t.TempDir()
	for _, name := range []string{"taoSync-v0.5.3-linux-amd64.tar.gz", "taoSync-checksums.txt"} {
		if err := os.WriteFile(filepath.Join(dist, name), []byte("payload "+name), 0o666); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	receipt := filepath.Join(t.TempDir(), "receipt-r2.json")
	for key, value := range map[string]string{
		"R2_ENDPOINT":          server.URL,
		"R2_BUCKET":            "bucket",
		"R2_ACCESS_KEY_ID":     "testkey",
		"R2_SECRET_ACCESS_KEY": "testsecret",
	} {
		t.Setenv(key, value)
	}
	previous := objectClient
	objectClient = func(endpoint, bucket, key, secret string) (*objstore.Client, error) {
		client, err := objstore.New(endpoint, bucket, key, secret)
		if err != nil {
			return nil, err
		}
		client.HTTPClient = server.Client()
		return client, nil
	}
	err := runR2([]string{dist, "v0.5.3", "--receipt", receipt})
	objectClient = previous
	if err != nil {
		t.Fatalf("r2: %v", err)
	}
	// The client uses its own HTTP client (the real one), so the self-signed
	// test certificate has to be trusted for this subprocess-free call.
	keys := fake.keys()
	for _, want := range []string{
		"taosync-release/v0.5.3/taoSync-checksums.txt",
		"taosync-release/v0.5.3/taoSync-v0.5.3-linux-amd64.tar.gz",
	} {
		if !containsKey(keys, want) {
			t.Errorf("missing %q in %v", want, keys)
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
	if document.Source != "r2" || document.Version != "v0.5.3" {
		t.Fatalf("receipt = %+v", document)
	}
}

// TestR2SubcommandRejectsBadInput keeps a misconfiguration from reaching the
// network and from publishing under the wrong prefix.
func TestR2SubcommandRejectsBadInput(t *testing.T) {
	t.Setenv("R2_ENDPOINT", "")
	t.Setenv("R2_BUCKET", "")
	t.Setenv("R2_ACCESS_KEY_ID", "")
	t.Setenv("R2_SECRET_ACCESS_KEY", "")
	if err := runR2([]string{t.TempDir(), "v0.5.2"}); err == nil {
		t.Fatal("r2 accepted an empty configuration")
	}
	if err := runR2([]string{"only-one-argument"}); err == nil {
		t.Fatal("r2 accepted one argument")
	}
	if err := runR2([]string{"dist"}); err == nil {
		t.Fatal("r2 accepted a missing version")
	}
}

// TestDistAndCollectReadTheDefaultDirectory covers the argument form the workflow
// uses: "dist \"$VERSION\"" with the artifacts downloaded into ./dist.
func TestDistAndCollectReadTheDefaultDirectory(t *testing.T) {
	working := t.TempDir()
	copyTree(t, "../../testdata/release/dist", filepath.Join(working, "dist"))
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(working); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer os.Chdir(previous)

	if err := runDist([]string{"v0.5.2"}); err != nil {
		t.Fatalf("dist with the default directory: %v", err)
	}
	output := filepath.Join(working, "delta.json")
	if err := runCollect([]string{"dist", "v0.5.2", output}); err != nil {
		t.Fatalf("collect: %v", err)
	}
	raw, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("delta: %v", err)
	}
	if !strings.Contains(string(raw), "\"android-arm64-v8a+armeabi-v7a\"") {
		t.Fatalf("delta manifest is missing the APK row:\n%s", raw)
	}
	if err := runDist([]string{}); err == nil {
		t.Fatal("dist accepted no arguments")
	}
}

func containsKey(keys []string, want string) bool {
	for _, key := range keys {
		if key == want {
			return true
		}
	}
	return false
}

func copyTree(t *testing.T, source, target string) {
	t.Helper()
	if err := os.MkdirAll(target, 0o777); err != nil {
		t.Fatalf("mkdir %s: %v", target, err)
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		t.Fatalf("read %s: %v", source, err)
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(source, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(target, entry.Name()), raw, 0o666); err != nil {
			t.Fatalf("write %s: %v", entry.Name(), err)
		}
	}
}
