package sync

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"opensync/internal/cryptfmt"
	"opensync/internal/storage"
)

// TestCryptTargetRoundTrip syncs into an encrypted mount and reads the plaintext
// back through a fresh crypt driver. The file crosses two chunk boundaries, so the
// record framing is exercised for real instead of with a single short block.
func TestCryptTargetRoundTrip(t *testing.T) {
	source := t.TempDir()
	cipherRoot := t.TempDir()
	plain := make([]byte, 2*cryptfmt.ChunkSize+7)
	for index := range plain {
		plain[index] = byte('a' + index%26)
	}
	if err := writeBytes(filepath.Join(source, "cross.bin"), plain); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := writeBytes(filepath.Join(source, "empty.bin"), nil); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	sourceMount := localMount(t, 1, "src", source)
	backing := localMount(t, 2, "vault-disk", cipherRoot)
	vault := cryptMount(t, 3, "vault", backing, "correct horse battery staple")
	client := newEngine(t, sourceMount, backing, vault)
	runner, rec := testRunner(t, client, Job{ID: 9, SrcPath: "/src", DstPaths: []string{"/vault"}, Method: MethodFullSync})
	result, err := rec.run(context.Background(), runner, 60)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskSuccess {
		t.Fatalf("status = %d: %v", result.Status, describe(result.Items))
	}
	entries, err := os.ReadDir(cipherRoot)
	if err != nil {
		t.Fatalf("read cipher root: %v", err)
	}
	ciphertext := make([]byte, 0, len(plain)+64)
	found := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		found++
		if entry.Name() == "cross.bin" {
			t.Fatal("a crypt mount encrypts file names on the backing disk")
		}
		if info, err := entry.Info(); err == nil && info.Size() > int64(len(plain)) {
			if raw, err := readBytes(filepath.Join(cipherRoot, entry.Name())); err == nil {
				ciphertext = raw
			}
		}
	}
	if found != 2 {
		t.Fatalf("backing disk holds %d entries, want 2", found)
	}
	if bytes.Equal(ciphertext, plain) {
		t.Fatal("the target file must be encrypted on disk")
	}
	if len(ciphertext) <= len(plain) {
		t.Fatalf("ciphertext %d bytes, plaintext %d: expected a TSBK header and tags", len(ciphertext), len(plain))
	}
	reader, err := storage.NewCryptDriver(backing.Driver, "/", "correct horse battery staple", false, "test")
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	var plaintext bytes.Buffer
	if err := reader.Download(context.Background(), "/cross.bin", &plaintext, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(plaintext.Bytes(), plain) {
		t.Fatalf("round trip returned %d bytes, want %d", plaintext.Len(), len(plain))
	}
	var empty bytes.Buffer
	if err := reader.Download(context.Background(), "/empty.bin", &empty, nil); err != nil {
		t.Fatalf("download empty: %v", err)
	}
	if empty.Len() != 0 {
		t.Fatalf("empty file round trip returned %d bytes", empty.Len())
	}
}

func writeBytes(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func readBytes(path string) ([]byte, error) { return os.ReadFile(path) }
