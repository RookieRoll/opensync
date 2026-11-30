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

// programNames are the executable member names a release archive may carry.
// The frozen Python tooling produced "taoSync"/"taoSync.exe"; scripts/build-go.sh
// produces "taosync"/"taosync.exe". Matching is case-insensitive so one rule
// covers both, and a future rename cannot silently publish an empty checksum
// list.
var programNames = map[string]bool{"taosync": true, "taosync.exe": true}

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
	prefix := strings.ToLower("taoSync-" + version + "-")
	rows := []trustmanifest.Build{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(strings.ToLower(name), prefix) {
			continue
		}
		path := filepath.Join(directory, name)
		target := name[len(prefix):]
		lowered := strings.ToLower(target)
		var digest string
		switch {
		case strings.HasSuffix(lowered, ".zip"):
			digest, err = zipProgramDigest(path)
			target = target[:len(target)-len(".zip")]
		case strings.HasSuffix(lowered, ".tar.gz"):
			digest, err = tarProgramDigest(path)
			target = target[:len(target)-len(".tar.gz")]
		case includeAPK && lowered == "android-debug.apk":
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

// isProgram reports whether an archive member is the release executable, in any
// of the spellings the frozen and Go builds produced, with or without "./".
func isProgram(member string) bool {
	return programNames[strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(member, "\\", "/"), "./"))]
}

// zipProgramDigest hashes the executable member of a zip archive.
func zipProgramDigest(path string) (string, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	defer archive.Close()
	for _, file := range archive.File {
		if file.FileInfo().IsDir() || !isProgram(file.Name) {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return "", fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		defer reader.Close()
		return digestReader(reader)
	}
	return "", fmt.Errorf("%s: missing the taoSync program", filepath.Base(path))
}

// tarProgramDigest hashes the executable member of a gzipped tar archive.
func tarProgramDigest(path string) (string, error) {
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
		if header.Typeflag != tar.TypeReg || !isProgram(header.Name) {
			continue
		}
		return digestReader(reader)
	}
	return "", fmt.Errorf("%s: missing the taoSync program", filepath.Base(path))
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
