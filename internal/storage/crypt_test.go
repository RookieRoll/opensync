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

	"opensync/internal/cryptfmt"
)

func newTestCrypt(t *testing.T) (*CryptDriver, *LocalDriver, string) {
	t.Helper()
	root := t.TempDir()
	backing, err := newLocalDriver(root, NewBoundary())
	if err != nil {
		t.Fatalf("backing: %v", err)
	}
	driver, err := NewCryptDriver(backing, "/vault", "passphrase-for-tests", false, "test-mount")
	if err != nil {
		t.Fatalf("crypt: %v", err)
	}
	return driver, backing, root
}

func TestCryptRoundTrip(t *testing.T) {
	driver, _, root := newTestCrypt(t)
	ctx := context.Background()
	payload := bytes.Repeat([]byte("ciphertext round trip "), 5000)
	size := int64(len(payload))

	if _, err := driver.Upload(ctx, "/docs/report.txt", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	physical, err := os.ReadDir(filepath.Join(root, "vault", "docs"))
	if err != nil || len(physical) != 1 || !strings.HasPrefix(physical[0].Name(), cryptfmt.Prefix) {
		t.Fatalf("physical names = %v, %v", physical, err)
	}
	var downloaded bytes.Buffer
	if err := driver.Download(ctx, "/docs/report.txt", &downloaded, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(downloaded.Bytes(), payload) {
		t.Fatal("plaintext mismatch after round trip")
	}
	entries, err := driver.List(ctx, "/docs", true)
	if err != nil || len(entries) != 1 || entries[0].Name != "report.txt" || entries[0].SizeOrZero() != size {
		t.Fatalf("list = %+v, %v", entries, err)
	}
	metadata, err := driver.FileMetadata(ctx, "/docs/report.txt")
	if err != nil || metadata.SizeOrZero() != size {
		t.Fatalf("metadata = %+v, %v", metadata, err)
	}
}

func TestCryptLongNameSideRecord(t *testing.T) {
	driver, _, root := newTestCrypt(t)
	ctx := context.Background()
	long := strings.Repeat("n", 200)
	size := int64(3)
	if _, err := driver.Upload(ctx, "/"+long, strings.NewReader("abc"), &size, nil); err != nil {
		t.Fatalf("upload long name: %v", err)
	}
	rows, err := os.ReadDir(filepath.Join(root, "vault"))
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected ciphertext plus side record, got %v, %v", rows, err)
	}
	var record string
	for _, row := range rows {
		if strings.HasPrefix(row.Name(), cryptfmt.RecordPrefix) {
			record = row.Name()
		}
	}
	if record == "" {
		t.Fatal("no side record written")
	}
	entries, err := driver.List(ctx, "/", false)
	if err != nil || len(entries) != 1 || entries[0].Name != long {
		t.Fatalf("list = %+v, %v", entries, err)
	}
	if err := driver.Delete(ctx, "/"+long); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if rows, err := os.ReadDir(filepath.Join(root, "vault")); err != nil || len(rows) != 0 {
		t.Fatalf("side record survived delete: %v, %v", rows, err)
	}
}

func TestCryptRejectsForeignAndCorruptData(t *testing.T) {
	driver, _, root := newTestCrypt(t)
	ctx := context.Background()
	size := int64(11)
	if _, err := driver.Upload(ctx, "/keep.bin", strings.NewReader("hello world"), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	physical, err := os.ReadDir(filepath.Join(root, "vault"))
	if err != nil || len(physical) != 1 {
		t.Fatalf("physical listing: %v, %v", physical, err)
	}
	path := filepath.Join(root, "vault", physical[0].Name())

	// A plaintext-named file is not part of the encrypted view.
	if err := os.WriteFile(filepath.Join(root, "vault", "clear.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := driver.List(ctx, "/", false)
	if err != nil || len(entries) != 1 || entries[0].Name != "keep.bin" {
		t.Fatalf("list with foreign file = %+v, %v", entries, err)
	}

	// Another passphrase cannot open this ciphertext.
	other, err := NewCryptDriver(driver.backing, "/vault", "different passphrase", false, "other")
	if err != nil {
		t.Fatalf("other crypt: %v", err)
	}
	if _, err := other.List(ctx, "/", false); err == nil {
		t.Fatal("foreign key listing must fail")
	}

	// A corrupted final record is rejected on download.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 0xff
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := driver.Download(ctx, "/keep.bin", &bytes.Buffer{}, nil); !errors.Is(err, cryptfmt.ErrInvalidBackupData) {
		t.Fatalf("corrupt download error = %v", err)
	}
}

func TestCryptRenameAndCancel(t *testing.T) {
	driver, _, _ := newTestCrypt(t)
	ctx := context.Background()
	size := int64(5)
	if _, err := driver.Upload(ctx, "/a.txt", strings.NewReader("hello"), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := Rename(ctx, driver, "/a.txt", "b.txt", nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	var out bytes.Buffer
	if err := driver.Download(ctx, "/b.txt", &out, nil); err != nil || out.String() != "hello" {
		t.Fatalf("download after rename: %q %v", out.String(), err)
	}
	if _, err := driver.FileMetadata(ctx, "/a.txt"); err == nil {
		t.Fatal("old name must be gone")
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := driver.Upload(cancelled, "/c.txt", strings.NewReader("x"), nil, nil); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled upload error = %v", err)
	}
	if err := driver.Download(cancelled, "/b.txt", &bytes.Buffer{}, nil); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled download error = %v", err)
	}
}

func TestCryptRejectsConflictingCiphertext(t *testing.T) {
	driver, backing, _ := newTestCrypt(t)
	ctx := context.Background()
	size := int64(4)
	if _, err := driver.Upload(ctx, "/x.bin", strings.NewReader("data"), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	// A file with the same encrypted name but another key must not be overwritten.
	other, err := cryptfmt.New("another passphrase")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := backing.List(ctx, "/vault", false)
	if err != nil || len(entries) != 1 {
		t.Fatalf("backing list: %v, %v", entries, err)
	}
	// Same physical component as this view, but produced under another key.
	foreign, err := driver.cipher.EncodeName("x.bin")
	if err != nil {
		t.Fatal(err)
	}
	var blob bytes.Buffer
	if err := cryptfmt.EncryptStream(ctx, other, &blob, strings.NewReader("data"), &size); err != nil {
		t.Fatal(err)
	}
	foreignSize := int64(blob.Len())
	if _, err := backing.Upload(ctx, "/vault/"+foreign, bytes.NewReader(blob.Bytes()), &foreignSize, nil); err != nil {
		t.Fatalf("seed foreign: %v", err)
	}
	if _, err := driver.Upload(ctx, "/x.bin", strings.NewReader("data"), &size, nil); err == nil {
		t.Fatal("overwriting another key's ciphertext must fail")
	} else {
		var namespace *cryptfmt.NamespaceError
		if !errors.As(err, &namespace) || namespace.Key != cryptfmt.KeyNameConflict {
			t.Fatalf("conflict error = %v", err)
		}
	}
}

func TestCryptDeleteHonoursMissingAndBusy(t *testing.T) {
	driver, _, _ := newTestCrypt(t)
	ctx := context.Background()
	if err := driver.Delete(ctx, "/nothing.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing delete error = %v", err)
	}
	if err := driver.Mkdir(ctx, "/sub/dir"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	kind, err := driver.EntryKind(ctx, "/sub/dir")
	if err != nil || kind != KindDir {
		t.Fatalf("dir kind = %v, %v", kind, err)
	}
	if err := driver.Delete(ctx, "/sub"); err != nil {
		t.Fatalf("delete tree: %v", err)
	}
}

func TestLongUnicodePathAfterReopen(t *testing.T) {
	ctx := context.Background()
	dir := "/" + strings.Repeat("文", 65)
	name := strings.Repeat("a", 225) + ".bin"
	file := dir + "/" + name
	for _, mode := range []string{"local", "crypt", "crypt-directories"} {
		t.Run(mode, func(t *testing.T) {
			backing, _ := newTestLocal(t)
			open := func() Driver {
				if mode == "local" {
					return backing
				}
				driver, err := NewCryptDriver(backing, "/vault", "test password", mode == "crypt-directories", "Test")
				if err != nil {
					t.Fatal(err)
				}
				return driver
			}
			driver := open()
			size := int64(4)
			if _, err := driver.Upload(ctx, file, strings.NewReader("keep"), &size, nil); err != nil {
				t.Fatal(err)
			}
			if mode == "local" {
				if _, err := driver.Upload(ctx, file, strings.NewReader("x"), &size, nil); err == nil {
					t.Fatal("short overwrite succeeded")
				}
			}
			reopened := open()
			list, err := reopened.List(ctx, dir, false)
			if err != nil || len(list) != 1 || list[0].Name != name {
				t.Fatalf("list=%v err=%v", list, err)
			}
			var data bytes.Buffer
			if err := reopened.Download(ctx, file, &data, nil); err != nil || data.String() != "keep" {
				t.Fatalf("read %q err=%v", data.String(), err)
			}
		})
	}
}
