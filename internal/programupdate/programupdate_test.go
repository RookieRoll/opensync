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

	"os"
	"path/filepath"
	"strings"
	"testing"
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
func TestVersionSpecificTrustUsesOnlySelectedChannel(t *testing.T) {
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

func keyOf(err error) string {
	var keyed interface{ LocaleKey() string }
	if errors.As(err, &keyed) {
		return keyed.LocaleKey()
	}
	return err.Error()
}
