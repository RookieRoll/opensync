package storage

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestLocal(t *testing.T) (*LocalDriver, string) {
	t.Helper()
	root := t.TempDir()
	driver, err := newLocalDriver(root, NewBoundary())
	if err != nil {
		t.Fatalf("local driver: %v", err)
	}
	return driver, root
}

func TestLocalTransferLifecycle(t *testing.T) {
	driver, root := newTestLocal(t)
	ctx := context.Background()
	payload := bytes.Repeat([]byte("taosync-local-transfer-"), 4096)
	size := int64(len(payload))

	if _, err := driver.Upload(ctx, "/nested/dir/file.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	onDisk, err := os.ReadFile(filepath.Join(root, "nested", "dir", "file.bin"))
	if err != nil || !bytes.Equal(onDisk, payload) {
		t.Fatalf("stored bytes differ: %v", err)
	}

	var downloaded bytes.Buffer
	if err := driver.Download(ctx, "/nested/dir/file.bin", &downloaded, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(downloaded.Bytes(), payload) {
		t.Fatal("download mismatch")
	}

	metadata, err := driver.FileMetadata(ctx, "/nested/dir/file.bin")
	if err != nil || metadata.SizeOrZero() != size || metadata.Fingerprint == "" {
		t.Fatalf("metadata = %+v, %v", metadata, err)
	}

	entries, err := driver.List(ctx, "/nested/dir", true)
	if err != nil || len(entries) != 1 || entries[0].Name != "file.bin" || entries[0].IsDir {
		t.Fatalf("list = %+v, %v", entries, err)
	}

	rangeData, err := driver.ReadRange(ctx, "/nested/dir/file.bin", 10, 20)
	if err != nil || !bytes.Equal(rangeData, payload[10:30]) {
		t.Fatalf("read range: %v", err)
	}

	if err := Rename(ctx, driver, "/nested/dir/file.bin", "renamed.bin", nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "nested", "dir", "renamed.bin")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}

	if err := Move(ctx, driver, "/nested/dir/renamed.bin", driver, "/other/place.bin", &size, nil); err != nil {
		t.Fatalf("move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "other", "place.bin")); err != nil {
		t.Fatalf("moved file missing: %v", err)
	}

	if err := driver.Delete(ctx, "/nested"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "nested")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("directory still present: %v", err)
	}
	kind, err := driver.EntryKind(ctx, "/other/place.bin")
	if err != nil || kind != KindFile {
		t.Fatalf("entry kind = %v, %v", kind, err)
	}
	if err := driver.Delete(ctx, "/other/place.bin"); err != nil {
		t.Fatalf("delete file: %v", err)
	}
	if kind, err := driver.EntryKind(ctx, "/other/place.bin"); err != nil || kind != KindMissing {
		t.Fatalf("missing kind = %v, %v", kind, err)
	}
}

func TestLocalRejectsEscapes(t *testing.T) {
	driver, root := newTestLocal(t)
	ctx := context.Background()
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	_ = os.WriteFile(outside, []byte("secret"), 0o644)
	defer os.Remove(outside)

	for _, path := range []string{"/../outside.txt", "../outside.txt", "/a/../../outside.txt"} {
		if _, err := driver.Resolve(path, false); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("Resolve(%q) = %v, want denied", path, err)
		}
	}

	size := int64(6)
	if _, err := driver.Upload(ctx, "/../outside.txt", strings.NewReader("hacked"), &size, nil); err == nil {
		t.Fatal("upload outside the root must fail")
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "secret" {
		t.Fatalf("outside file was modified: %q %v", data, err)
	}

	link := filepath.Join(root, "escape")
	if err := os.Symlink(filepath.Dir(root), link); err == nil {
		if _, err := driver.Resolve("/escape/outside.txt", false); !errors.Is(err, ErrPathDenied) {
			t.Fatalf("symlink escape allowed: %v", err)
		}
		if err := driver.Download(ctx, "/escape/outside.txt", &bytes.Buffer{}, nil); err == nil {
			t.Fatal("download through a symlink must fail")
		}
	}
}

func TestLocalBlockedByBoundary(t *testing.T) {
	root := t.TempDir()
	boundary := NewBoundary(root)
	if _, err := newLocalDriver(filepath.Join(root, "data"), boundary); !errors.Is(err, ErrPathDenied) {
		t.Fatalf("mount inside a protected tree must fail: %v", err)
	}
	if _, err := NewLocalDriver(Config{"root_path": filepath.Join(root, "missing")}); err == nil {
		t.Fatal("missing root must fail")
	}
	if _, err := NewLocalDriver(Config{}); err == nil {
		t.Fatal("missing root_path must fail")
	}
}

func TestLocalCancellation(t *testing.T) {
	driver, _ := newTestLocal(t)
	payload := bytes.Repeat([]byte("x"), 512*1024)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	size := int64(len(payload))
	if _, err := driver.Upload(ctx, "/cancelled.bin", bytes.NewReader(payload), &size, nil); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled upload error = %v", err)
	}
	if _, err := driver.Upload(context.Background(), "/cancelled.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("seed upload: %v", err)
	}
	if err := driver.Download(ctx, "/cancelled.bin", &bytes.Buffer{}, nil); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled download error = %v", err)
	}
}

func TestLocalUploadSizeMismatch(t *testing.T) {
	driver, root := newTestLocal(t)
	declared := int64(10)
	if _, err := driver.Upload(context.Background(), "/short.bin", strings.NewReader("abc"), &declared, nil); err == nil {
		t.Fatal("short source must fail")
	}
	if _, err := os.Stat(filepath.Join(root, "short.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partial destination was published: %v", err)
	}
}

func TestLocalFingerprintMatchesFrozenShape(t *testing.T) {
	got := FileFingerprint("local", uint64(1), uint64(2), int64(3))
	// The frozen helper hashes the JSON ["local",1,2,3]; verify the shape and
	// determinism, and that empty metadata has no marker.
	if !strings.HasPrefix(got, "local:sha256:") || len(got) != len("local:sha256:")+64 {
		t.Fatalf("fingerprint shape = %q", got)
	}
	if other := FileFingerprint("local", uint64(1), uint64(2), int64(3)); other != got {
		t.Fatal("fingerprint is not deterministic")
	}
	if FileFingerprint("local", nil, "", nil) != "" {
		t.Fatal("empty metadata must have no fingerprint")
	}
}
