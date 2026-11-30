// Package releasechecks reimplements the frozen release tooling: archive
// manifest hashing, publish receipts, mirror availability probing and the
// stable/dev/latest split. The manifest wire format itself lives in
// internal/trustmanifest so the tooling and the API service share one parser.
package releasechecks

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"taosync/internal/trustmanifest"
)

// Manifest hashes the executable program inside every release archive whose name
// matches "taoSync-<version>-<arch>.<ext>", in file-name order. This mirrors
// scripts/release-checksums.py: the digest covers the extracted executable, not
// the surrounding archive, so a re-zipped archive keeps the same digest.
func Manifest(directory, version, stamp string, includeAPK bool) ([]trustmanifest.Build, error) {
	if !trustmanifest.IsLabel(version) {
		return nil, fmt.Errorf("invalid build version")
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	prefix := "taoSync-" + version + "-"
	rows := []trustmanifest.Build{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, prefix) {
			continue
		}
		path := filepath.Join(directory, name)
		target := strings.TrimPrefix(name, prefix)
		var digest string
		switch {
		case strings.HasSuffix(target, ".zip"):
			executable := "taoSync"
			if strings.HasPrefix(target, "windows-") {
				executable = "taoSync.exe"
			}
			digest, err = zipExecutableDigest(path, executable)
			target = strings.TrimSuffix(target, ".zip")
		case strings.HasSuffix(target, ".tar.gz"):
			digest, err = tarExecutableDigest(path)
			target = strings.TrimSuffix(target, ".tar.gz")
		case includeAPK && target == "android-debug.apk":
			digest, err = fileDigest(path)
			target = "android-arm64-v8a+armeabi-v7a"
		case includeAPK:
			return nil, fmt.Errorf("unknown executable artifact: %s", name)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, trustmanifest.Build{Version: version, Arch: target, SHA256: digest, PublishedAt: stamp})
	}
	return rows, nil
}

// zipExecutableDigest hashes one named member of a zip archive.
func zipExecutableDigest(path, member string) (string, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	defer archive.Close()
	for _, file := range archive.File {
		if file.Name != member {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return "", fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		defer reader.Close()
		return digestReader(reader)
	}
	return "", fmt.Errorf("%s: missing %s", filepath.Base(path), member)
}

// tarExecutableDigest hashes the "taoSync" member of a gzipped tar archive,
// accepting the "./taoSync" spelling the desktop builds produce.
func tarExecutableDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	defer compressed.Close()
	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		if header.Typeflag != tar.TypeReg || (header.Name != "taoSync" && header.Name != "./taoSync") {
			continue
		}
		return digestReader(reader)
	}
	return "", fmt.Errorf("%s: missing taoSync", filepath.Base(path))
}

func fileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return digestReader(file)
}

func digestReader(reader io.Reader) (string, error) {
	hash := sha256.New()
	if _, err := io.Copy(hash, reader); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
