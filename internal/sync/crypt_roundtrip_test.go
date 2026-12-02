package sync

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"opensync/internal/cryptfmt"
	"opensync/internal/storage"
)

// TestCryptSyncRoundTripWithLongName is the acceptance check for an encrypted
// target: a plain local directory synced into a crypt view must read back byte for
// byte, keep long file names behind their side record, and be a no-op on the next
// run.
func TestCryptSyncRoundTripWithLongName(t *testing.T) {
	const passphrase = "correct horse battery staple"
	source := t.TempDir()
	cipherRoot := t.TempDir()
	shortData := []byte("short name payload")
	longName := strings.Repeat("n", 150) + ".txt"
	longData := make([]byte, 3001)
	for index := range longData {
		longData[index] = byte(index % 251)
	}
	nestedData := []byte("nested readme")
	if err := writeBytes(filepath.Join(source, "notes.txt"), shortData); err != nil {
		t.Fatalf("write short: %v", err)
	}
	if err := writeBytes(filepath.Join(source, longName), longData); err != nil {
		t.Fatalf("write long: %v", err)
	}
	if err := writeBytes(filepath.Join(source, "docs", "readme.md"), nestedData); err != nil {
		t.Fatalf("write nested: %v", err)
	}
	sourceMount := localMount(t, 1, "src", source)
	backing := localMount(t, 2, "vault-disk", cipherRoot)
	vault := cryptMount(t, 3, "vault", backing, passphrase)
	client := newEngine(t, sourceMount, backing, vault)
	runner, rec := testRunner(t, client, Job{ID: 13, SrcPath: "/src", DstPaths: []string{"/vault"}, Method: MethodFullSync})
	result, err := rec.run(context.Background(), runner, 91)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Status != TaskSuccess {
		t.Fatalf("status = %d: %v", result.Status, describe(result.Items))
	}

	rootEntries, err := os.ReadDir(cipherRoot)
	if err != nil {
		t.Fatalf("read cipher root: %v", err)
	}
	names := make([]string, 0, len(rootEntries))
	for _, entry := range rootEntries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	t.Logf("cipher root entries: %v", names)
	inline, records, dirs := 0, 0, 0
	for _, entry := range rootEntries {
		switch {
		case entry.IsDir():
			dirs++
			if entry.Name() != "docs" {
				t.Fatalf("a plaintext directory name must stay readable, got %q", entry.Name())
			}
		case strings.HasPrefix(entry.Name(), cryptfmt.RecordPrefix):
			records++
		case strings.HasPrefix(entry.Name(), cryptfmt.LongPrefix):
			inline++
		case strings.HasPrefix(entry.Name(), cryptfmt.Prefix):
			inline++
		default:
			t.Fatalf("unencrypted backing name %q", entry.Name())
		}
	}
	if inline != 2 || records != 1 || dirs != 1 {
		t.Fatalf("inline=%d records=%d dirs=%d, want 2/1/1", inline, records, dirs)
	}
	var dataName, recordName string
	for _, entry := range rootEntries {
		switch {
		case strings.HasPrefix(entry.Name(), cryptfmt.LongPrefix):
			dataName = entry.Name()
		case strings.HasPrefix(entry.Name(), cryptfmt.RecordPrefix):
			recordName = entry.Name()
		}
	}
	if recordName != cryptfmt.RecordPrefix+strings.TrimPrefix(dataName, cryptfmt.LongPrefix) {
		t.Fatalf("side record %q does not belong to %q", recordName, dataName)
	}
	t.Logf("long name data=%s record=%s", dataName, recordName)

	reader, err := storage.NewCryptDriver(backing.Driver, "/", passphrase, false, "test")
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	listed, err := reader.List(context.Background(), "/", false)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	visible := make([]string, 0, len(listed))
	for _, entry := range listed {
		visible = append(visible, entry.Name)
	}
	sort.Strings(visible)
	t.Logf("plaintext view: %v", visible)
	for _, want := range []string{"docs", "notes.txt", longName} {
		found := false
		for _, name := range visible {
			if name == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("the crypt view lost %q: %v", want, visible)
		}
	}
	for path, want := range map[string][]byte{
		"/notes.txt":      shortData,
		"/" + longName:    longData,
		"/docs/readme.md": nestedData,
	} {
		buffer := &bytes.Buffer{}
		if err := reader.Download(context.Background(), path, buffer, nil); err != nil {
			t.Fatalf("download %s: %v", path, err)
		}
		if !bytes.Equal(buffer.Bytes(), want) {
			t.Fatalf("%s round trip returned %d bytes, want %d", path, buffer.Len(), len(want))
		}
		t.Logf("read back %s: %d bytes, identical", path, buffer.Len())
	}

	second, err := rec.run(context.Background(), runner, 92)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if second.Status != TaskSuccess {
		t.Fatalf("second status = %d: %v", second.Status, describe(second.Items))
	}
	if copies := copiesOf(second.Items); copies != 0 {
		t.Fatalf("the second run copied %d files, want 0: %v", copies, describe(second.Items))
	}
}
