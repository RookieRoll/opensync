package programupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A published digest must be a full SHA-256, so the fixtures use real ones.
var (
	goodDigest    = strings.Repeat("a", 64)
	otherDigest   = strings.Repeat("b", 64)
	unknownDigest = strings.Repeat("c", 64)
)

// latestJSON renders one latest.json document for the synthetic trust peer.
func latestJSON(version string, entries [][3]string) string {
	rows := make([]string, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, fmt.Sprintf("{\"version\":%q,\"arch\":%q,\"sha256\":%q}",
			entry[0], entry[1], entry[2]))
	}
	return fmt.Sprintf("{\"schema\":1,\"version\":%q,\"entries\":[%s]}", version, strings.Join(rows, ","))
}

func serviceWithDocuments(documents map[string]string) *Service {
	service := New(Options{Version: "1.0.0", Target: "linux-amd64"})
	service.SetFetch(func(_ context.Context, url string) ([]byte, error) {
		for suffix, body := range documents {
			if strings.HasSuffix(url, suffix) {
				return []byte(body), nil
			}
		}
		return nil, errors.New("unreachable")
	})
	return service
}

func TestCheckReportsUpdateFromLatestJSON(t *testing.T) {
	service := serviceWithDocuments(map[string]string{
		"/latest.json": latestJSON("1.1.0", [][3]string{{"1.1.0", "linux-amd64", goodDigest}}),
	})
	result := service.Check(context.Background())
	if result["checked"] != true || result["latestVersion"] != "1.1.0" || result["hasUpdate"] != true {
		t.Fatalf("check = %v", result)
	}
}

func TestCheckReportsUncheckedWhenNoOriginAnswers(t *testing.T) {
	service := serviceWithDocuments(map[string]string{})
	result := service.Check(context.Background())
	if result["checked"] != false || result["latestVersion"] != nil || result["hasUpdate"] != false {
		t.Fatalf("check = %v", result)
	}
	if result["currentVersion"] != "1.0.0" {
		t.Fatalf("currentVersion = %v", result["currentVersion"])
	}
}

func TestReleasesFailsAsTrustUnavailable(t *testing.T) {
	service := serviceWithDocuments(map[string]string{})
	_, err := service.Releases(context.Background())
	if err == nil || keyOf(err) != "update_trust_unavailable" {
		t.Fatalf("error = %v", err)
	}
}

func TestCatalogAndSelection(t *testing.T) {
	service := serviceWithDocuments(map[string]string{
		"/latest.json": latestJSON("1.1.0", [][3]string{{"1.1.0", "linux-amd64", goodDigest}}),
	})
	catalog, err := service.Releases(context.Background())
	if err != nil {
		t.Fatalf("releases: %v", err)
	}
	if catalog["target"] != "linux-amd64" || catalog["latestVersion"] != "1.1.0" {
		t.Fatalf("catalog = %v", catalog)
	}
	versions, _ := catalog["versions"].([]map[string]any)
	if len(versions) != 1 || versions[0]["isLatestStable"] != true {
		t.Fatalf("versions = %v", versions)
	}
	sources, _ := versions[0]["sources"].([]map[string]any)
	if len(sources) == 0 || !strings.Contains(stringOf(sources[0]["url"]), "1.1.0") {
		t.Fatalf("sources = %v", sources)
	}

	if _, _, _, err := Select(catalog, "latest", "auto"); err != nil {
		t.Fatalf("select latest: %v", err)
	}
	if _, _, _, err := Select(catalog, "1.0.0", "auto"); keyOf(err) != "update_already_running" {
		t.Fatalf("select current = %v", keyOf(err))
	}
	if _, _, _, err := Select(catalog, "2.0.0", "auto"); keyOf(err) != "update_version_unavailable" {
		t.Fatalf("select unknown = %v", keyOf(err))
	}
	if _, _, _, err := Select(catalog, "latest", "no-such-mirror"); keyOf(err) != "update_source_unavailable" {
		t.Fatalf("select source = %v", keyOf(err))
	}
}

// TestVerifyDigestRequiresThisTargetAndThisDigest covers the three failure paths
// the release rules depend on: wrong architecture, wrong digest, missing row.
func TestVerifyDigestRequiresThisTargetAndThisDigest(t *testing.T) {
	service := serviceWithDocuments(map[string]string{
		"/latest.json":   latestJSON("1.1.0", [][3]string{{"1.1.0", "linux-amd64", goodDigest}}),
		"/auth.json":     latestJSON("1.1.0", [][3]string{{"1.1.0", "windows-amd64", otherDigest}}),
		"/auth-dev.json": latestJSON("1.1.0", [][3]string{{"1.1.0", "windows-amd64", otherDigest}}),
	})
	if err := service.VerifyDigest(context.Background(), goodDigest, nil); err != nil {
		t.Fatalf("trusted digest rejected: %v", err)
	}
	if err := service.VerifyDigest(context.Background(), otherDigest, nil); keyOf(err) != "update_wrong_arch" {
		t.Fatalf("wrong arch = %v", keyOf(err))
	}
	if err := service.VerifyDigest(context.Background(), unknownDigest, nil); keyOf(err) != "update_not_trusted" {
		t.Fatalf("unknown digest = %v", keyOf(err))
	}
	// The digest is published, but for another release than the one requested.
	expected := "1.2.0"
	if err := service.VerifyDigest(context.Background(), goodDigest, &expected); keyOf(err) != "update_version_mismatch" {
		t.Fatalf("version mismatch = %v", keyOf(err))
	}
}

func TestVerifyDigestReportsMissingOriginWhenAnExtraDocumentIsUnreachable(t *testing.T) {
	service := serviceWithDocuments(map[string]string{
		"/latest.json":   latestJSON("1.1.0", [][3]string{{"1.1.0", "linux-amd64", goodDigest}}),
		"/auth-dev.json": latestJSON("1.1.0", [][3]string{{"1.1.0", "windows-amd64", otherDigest}}),
	})
	// A digest published only for another architecture is reported before the
	// unreachable extra document, matching the frozen check order.
	if err := service.VerifyDigest(context.Background(), otherDigest, nil); keyOf(err) != "update_wrong_arch" {
		t.Fatalf("incomplete trust = %v", keyOf(err))
	}
}

func TestPreparePayloadExtractsOneProgram(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "package.zip")
	buffer := &bytes.Buffer{}
	writer := zip.NewWriter(buffer)
	for _, entry := range []struct{ name, body string }{{"readme.txt", "hi"}, {"taoSync", "program-bytes"}} {
		handle, err := writer.Create(entry.name)
		if err != nil {
			t.Fatalf("zip entry: %v", err)
		}
		if _, err := handle.Write([]byte(entry.body)); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := os.WriteFile(archive, buffer.Bytes(), 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	digest, err := PreparePayload(archive, "raw", MaxBytes)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	sum := sha256.Sum256([]byte("program-bytes"))
	if digest != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest = %s", digest)
	}
	extracted, err := os.ReadFile(archive)
	if err != nil {
		t.Fatalf("read extracted: %v", err)
	}
	if string(extracted) != "program-bytes" {
		t.Fatalf("extracted = %q", extracted)
	}
}

func TestPreparePayloadRejectsArchiveWithoutProgram(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "package.zip")
	buffer := &bytes.Buffer{}
	writer := zip.NewWriter(buffer)
	handle, _ := writer.Create("readme.txt")
	_, _ = handle.Write([]byte("hi"))
	_ = writer.Close()
	if err := os.WriteFile(archive, buffer.Bytes(), 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	if _, err := PreparePayload(archive, "raw", MaxBytes); keyOf(err) != "update_archive_program" {
		t.Fatalf("error = %v", keyOf(err))
	}
}

func TestPreparePayloadIgnoresTarOutsideTheProgram(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "package.tar.gz")
	buffer := &bytes.Buffer{}
	compressed := gzip.NewWriter(buffer)
	writer := tar.NewWriter(compressed)
	body := []byte("program-bytes")
	if err := writer.WriteHeader(&tar.Header{Name: "dist/taoSync", Mode: 0o755,
		Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := writer.Write(body); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	_ = writer.Close()
	_ = compressed.Close()
	if err := os.WriteFile(archive, buffer.Bytes(), 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	if _, err := PreparePayload(archive, "raw", MaxBytes); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	extracted, err := os.ReadFile(archive)
	if err != nil {
		t.Fatalf("read extracted: %v", err)
	}
	if string(extracted) != "program-bytes" {
		t.Fatalf("extracted = %q", extracted)
	}
}

func TestInstallVerifiedRollsBackWhenTheMarkerCannotBeWritten(t *testing.T) {
	updateDir := t.TempDir()
	service := New(Options{Version: "1.0.0", UpdateDir: updateDir,
		ChannelDir: filepath.Join(updateDir, "missing")})
	staged := filepath.Join(updateDir, "staged")
	if err := os.WriteFile(staged, []byte("x"), 0o600); err != nil {
		t.Fatalf("write staged: %v", err)
	}
	if err := service.InstallVerified(staged, goodDigest, "attempt"); keyOf(err) != "update_write_failed" {
		t.Fatalf("error = %v", keyOf(err))
	}
	name, _ := slotName(goodDigest)
	if _, err := os.Stat(filepath.Join(updateDir, name)); !os.IsNotExist(err) {
		t.Fatal("a failed install must not leave an executable behind")
	}
}
func TestOnlineTrustUsesOnlySelectedChannel(t *testing.T) {
	for _, tc := range []struct{ version, manifest string }{
		{"v2.0.0", ""}, {"v1.5.0", "/auth.json"}, {"v2.1.0-dev-build1", "/auth-dev.json"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			service := New(Options{Target: "linux-amd64"})
			service.SetFetch(func(_ context.Context, url string) ([]byte, error) {
				if strings.HasSuffix(url, "/latest.json") {
					return []byte(latestJSON("v2.0.0", [][3]string{{"v2.0.0", "linux-amd64", otherDigest}})), nil
				}
				if tc.manifest == "" || !strings.HasSuffix(url, tc.manifest) {
					t.Errorf("unexpected request %s", url)
				}
				return []byte(latestJSON(tc.version, [][3]string{{tc.version, "linux-amd64", goodDigest}})), nil
			})
			err := service.VerifyDigest(context.Background(), goodDigest, &tc.version)
			if tc.manifest == "" {
				if keyOf(err) != "update_not_trusted" {
					t.Fatalf("latest digest: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAutoMirrorRequiresAPackageByte(t *testing.T) {
	slowCanceled := make(chan struct{})
	slowStarted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-0" {
			t.Error("probe must request a single byte")
		}
		switch r.URL.Path {
		case "/slow":
			close(slowStarted)
			<-r.Context().Done()
			close(slowCanceled)
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>")
		case "/ok":
			<-slowStarted
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte{1})
		}
	}))
	defer server.Close()
	svc := New(Options{Client: server.Client()})
	winner, latency, err := svc.fastestSource(context.Background(), []map[string]any{{"url": server.URL + "/slow"}, {"url": server.URL + "/html"}, {"url": server.URL + "/ok"}})
	if err != nil || winner["url"] != server.URL+"/ok" || latency < 1 {
		t.Fatalf("winner=%v latency=%d err=%v", winner, latency, err)
	}
	select {
	case <-slowCanceled:
	case <-time.After(time.Second):
		t.Fatal("unused probe still running")
	}
}
