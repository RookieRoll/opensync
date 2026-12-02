// Regenerate the synthetic release inputs from the repository root with
// go run ./scripts/release-fixtures.go [-out testdata/release].
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"opensync/internal/releasemeta"
)

func main() {
	out := flag.String("out", "testdata/release", "fixture output directory")
	flag.Parse()
	if err := generate(*out); err != nil {
		log.Fatal(err)
	}
}

func generate(out string) error {
	for _, dir := range []string{"dist", "dist-case", "receipts", "manifests"} {
		if err := os.MkdirAll(filepath.Join(out, dir), 0755); err != nil {
			return err
		}
	}
	for _, fixture := range []struct{ dir, arch, member, extension string }{
		{"dist", "windows-amd64", "taoSync.exe", ".zip"},
		{"dist", "linux-StaticX-amd64", "taoSync", ".zip"},
		{"dist", "darwin-arm64", "./taoSync", ".tar.gz"},
		{"dist", "linux-arm-v7", "taoSync", ".tar.gz"},
		{"dist-case", "windows-amd64", "taosync.exe", ".zip"},
		{"dist-case", "linux-amd64", "taosync", ".tar.gz"},
	} {
		var archive bytes.Buffer
		payload := []byte(strings.Repeat(fmt.Sprintf("TaoSync synthetic release payload for %s\n", fixture.arch), 32))
		var err error
		if fixture.extension == ".zip" {
			err = writeZip(&archive, fixture.member, payload)
		} else {
			err = writeTar(&archive, fixture.member, payload)
		}
		if err != nil {
			return err
		}
		path := filepath.Join(out, fixture.dir, "taoSync-v0.5.2-"+fixture.arch+fixture.extension)
		if err := os.WriteFile(path, archive.Bytes(), 0644); err != nil {
			return err
		}
	}

	build := func(version, arch, digit, date string) releasemeta.Build {
		return releasemeta.Build{Version: version, Arch: arch, SHA256: strings.Repeat(digit, 64), PublishedAt: date + "T01:00:00Z"}
	}
	legacy, err := releasemeta.EncodeManifest([]releasemeta.Build{
		build("v0.5.1-dev-test-build3", "linux-amd64", "1", "2026-11-20"),
		build("v0.5.1-pre-build0", "linux-amd64", "2", "2026-11-21"),
		build("v0.5.0", "linux-amd64", "3", "2026-11-18"),
		build("v0.5.1", "linux-amd64", "4", "2026-11-22"),
	}, releasemeta.EncodeOptions{VersionSources: map[string][]string{
		"v0.5.1":                 {"github"},
		"v0.5.0":                 {"github"},
		"v0.5.1-pre-build0":      {"r2"},
		"v0.5.1-dev-test-build3": {"r2"},
	}})
	if err != nil {
		return err
	}
	delta, err := releasemeta.EncodeManifest([]releasemeta.Build{
		build("v0.5.2", "linux-amd64", "5", "2026-11-27"),
		build("v0.5.2", "windows-amd64", "6", "2026-11-27"),
	}, releasemeta.EncodeOptions{})
	if err != nil {
		return err
	}
	for path, data := range map[string][]byte{
		"manifests/legacy.json":        legacy,
		"manifests/delta.json":         delta,
		"receipts/receipt-github.json": []byte(`{"source":"github","version":"v0.5.2"}` + "\n"),
		"receipts/receipt-r2.json":     []byte(`{"source":"r2","version":"v0.5.2","presentVersions":["v0.5.2","v0.5.1-pre-build0"]}` + "\n"),
	} {
		if err := os.WriteFile(filepath.Join(out, path), data, 0644); err != nil {
			return err
		}
	}
	return nil
}

func writeZip(dst io.Writer, name string, data []byte) error {
	z := zip.NewWriter(dst)
	header := zip.FileHeader{Name: name, Method: zip.Store, Modified: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)}
	header.SetMode(0755)
	member, err := z.CreateHeader(&header)
	if err != nil {
		return err
	}
	if _, err := member.Write(data); err != nil {
		return err
	}
	return z.Close()
}

func writeTar(dst io.Writer, name string, data []byte) error {
	gz := gzip.NewWriter(dst)
	t := tar.NewWriter(gz)
	if err := t.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(data)), ModTime: time.Unix(1764288000, 0)}); err != nil {
		return err
	}
	if _, err := t.Write(data); err != nil {
		return err
	}
	if err := t.Close(); err != nil {
		return err
	}
	return gz.Close()
}
