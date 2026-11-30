package releasechecks_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taosync/internal/releasechecks"
	"taosync/internal/trustmanifest"
)

// TestManifestAcceptsTheBuildScriptProgramName pins the W7 integration finding:
// scripts/build-go.sh writes the binary as "taosync"/"taosync.exe" while the
// archive keeps the historical "taoSync-<version>-<arch>" name. Asset matching is
// case-insensitive on the file name and on the member name, so the digest is
// taken from the lowercase program instead of silently producing an empty list.
func TestManifestAcceptsTheBuildScriptProgramName(t *testing.T) {
	rows, err := releasechecks.Manifest(fixtures+"/dist-case", "v0.5.2", "2026-11-28T00:00:00Z", true)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	got := map[string]string{}
	for _, row := range rows {
		got[row.Arch] = row.SHA256
	}
	want := []string{"android-arm64-v8a+armeabi-v7a", "linux-amd64", "windows-amd64"}
	if len(got) != len(want) {
		t.Fatalf("architectures = %v, want %v", keys(got), want)
	}
	for _, arch := range want {
		if got[arch] == "" {
			t.Fatalf("%s was not hashed", arch)
		}
	}
	// The same payload in a lowercase-member archive must hash identically to the
	// capitalised one: the digest covers the program, not its name.
	capital, err := releasechecks.Manifest(fixtures+"/dist", "v0.5.2", "", false)
	if err != nil {
		t.Fatalf("manifest (capitalised names): %v", err)
	}
	for _, row := range capital {
		if row.Arch != "windows-amd64" {
			continue
		}
		if got["windows-amd64"] != row.SHA256 {
			t.Fatalf("lowercase member digest %q != capitalised %q for the same payload",
				got["windows-amd64"], row.SHA256)
		}
	}
}

// TestDistRejectsArchivesWithoutTheProgram keeps a wrongly packed archive from
// publishing an unrelated digest or none at all.
func TestDistRejectsArchivesWithoutTheProgram(t *testing.T) {
	dir := t.TempDir()
	// A zip that contains a readme but no program.
	path := filepath.Join(dir, "taoSync-v0.5.2-linux-amd64.zip")
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	writer, err := archive.Create("README.md")
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	writer.Write([]byte("no program here"))
	archive.Close()
	if err := os.WriteFile(path, buffer.Bytes(), 0o666); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	if _, err := releasechecks.Manifest(dir, "v0.5.2", "", false); err == nil {
		t.Fatal("archive without the program was accepted")
	} else if !strings.Contains(err.Error(), "missing the taoSync program") {
		t.Fatalf("error = %q", err)
	}

	// Same for a tarball.
	dir = t.TempDir()
	path = filepath.Join(dir, "taoSync-v0.5.2-linux-arm-v7.tar.gz")
	buffer.Reset()
	compressed := gzip.NewWriter(&buffer)
	archive = zip.NewWriter(compressed) // placeholder to keep imports tidy
	_ = archive
	tarball := tar.NewWriter(compressed)
	tarball.WriteHeader(&tar.Header{Name: "notes.txt", Mode: 0o644, Size: 4, Typeflag: tar.TypeReg})
	tarball.Write([]byte("docs"))
	tarball.Close()
	compressed.Close()
	if err := os.WriteFile(path, buffer.Bytes(), 0o666); err != nil {
		t.Fatalf("write tarball: %v", err)
	}
	if _, err := releasechecks.Manifest(dir, "v0.5.2", "", false); err == nil {
		t.Fatal("tarball without the program was accepted")
	}
}

// TestSplitRejectsTamperedLatestRows covers the three rejection paths the client
// updater depends on for all three documents: a wrong arch, a wrong digest and a
// missing row.
func TestSplitRejectsTamperedLatestRows(t *testing.T) {
	broken := []trustmanifest.Build{
		{Version: "v0.5.2", Arch: "linux-amd64-wrong", SHA256: strings.Repeat("5", 64)},
	}
	genuine := []trustmanifest.Build{
		{Version: "v0.5.2", Arch: "linux-amd64", SHA256: strings.Repeat("5", 64)},
		{Version: "v0.5.2", Arch: "windows-amd64", SHA256: strings.Repeat("6", 64)},
	}
	cases := map[string]struct {
		published []trustmanifest.Build
		message   string
	}{
		"wrong arch":   {broken, "is not a built artifact"},
		"wrong sha256": {[]trustmanifest.Build{{Version: "v0.5.2", Arch: "linux-amd64", SHA256: strings.Repeat("9", 64)}}, "expected " + strings.Repeat("5", 64)},
		"missing row":  {genuine[:1], "is missing"},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			err := releasechecks.VerifyRows("latest.json", testCase.published, genuine)
			if err == nil {
				t.Fatalf("tampered rows were accepted")
			}
			if !strings.Contains(err.Error(), testCase.message) {
				t.Fatalf("error = %q, want it to mention %q", err, testCase.message)
			}
		})
	}
	// The genuine rows must pass, otherwise the rejections above prove nothing.
	if err := releasechecks.VerifyRows("latest.json", genuine, genuine); err != nil {
		t.Fatalf("genuine rows rejected: %v", err)
	}
}
