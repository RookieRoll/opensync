package programupdate

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// payload limits mirror updatePackage's constants.
const (
	payloadChunk      = 128 * 1024
	payloadMaxEntries = 4096
	payloadMetadata   = 2 << 20
)

// PreparePayload is updatePackage.prepare_payload: leave only the candidate
// executable inside the staged file and return its SHA-256. An archive is
// unpacked in place; a bare executable is returned by its own digest.
func PreparePayload(upload, rawDigest string, limit int64) (string, error) {
	source, err := os.Open(upload)
	if err != nil {
		return "", fail("update_write_failed")
	}
	magic := make([]byte, 4)
	read, _ := io.ReadFull(source, magic)
	_, _ = source.Seek(0, io.SeekStart)
	archiveKind := ""
	switch {
	case read >= 2 && magic[0] == 0x1f && magic[1] == 0x8b:
		archiveKind = "tar"
	case read >= 4 && magic[0] == 'P' && magic[1] == 'K':
		archiveKind = "zip"
	default:
		_ = source.Close()
		return rawDigest, nil
	}
	staged, err := os.CreateTemp(filepath.Dir(upload), "payload-")
	if err != nil {
		_ = source.Close()
		return "", fail("update_stage_failed")
	}
	stagedName := staged.Name()
	var digest string
	var unpackErr error
	if archiveKind == "tar" {
		digest, unpackErr = unpackTar(source, staged, limit)
	} else {
		digest, unpackErr = unpackZip(upload, staged, limit)
	}
	closeErr := staged.Close()
	_ = source.Close()
	if unpackErr == nil && closeErr != nil {
		unpackErr = fail("update_write_failed")
	}
	if unpackErr != nil {
		_ = os.Remove(stagedName)
		return "", unpackErr
	}
	if err := os.Rename(stagedName, upload); err != nil {
		_ = os.Remove(stagedName)
		return "", fail("update_write_failed")
	}
	return digest, nil
}

// programEntry reports whether an archive member is the desktop executable.
func programEntry(name string) bool {
	cleaned := strings.ReplaceAll(name, "\\", "/")
	if strings.Contains(cleaned, "..") || path.IsAbs(cleaned) ||
		(len(cleaned) > 1 && cleaned[1] == ':') {
		return false
	}
	base := path.Base(cleaned)
	return base == "opensync" || base == "opensync.exe" || base == "taoSync" || base == "taoSync.exe"
}

// copyProgram streams one archive member into the staged file within the size budget.
func copyProgram(source io.Reader, output io.Writer, size, limit int64) (string, error) {
	if size <= 0 || size > limit {
		return "", fail("update_size")
	}
	hash := sha256.New()
	var copied int64
	buffer := make([]byte, payloadChunk)
	for {
		read, err := source.Read(buffer)
		if read > 0 {
			copied += int64(read)
			if copied > size {
				return "", fail("update_archive_invalid")
			}
			if _, writeErr := output.Write(buffer[:read]); writeErr != nil {
				return "", fail("update_write_failed")
			}
			hash.Write(buffer[:read])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fail("update_archive_invalid")
		}
	}
	if copied != size {
		return "", fail("update_archive_invalid")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// unpackZip is updatePackage._unzip: exactly one plain executable member.
func unpackZip(upload string, output *os.File, limit int64) (string, error) {
	archive, err := zip.OpenReader(upload)
	if err != nil {
		return "", fail("update_archive_invalid")
	}
	defer archive.Close()
	if len(archive.File) > payloadMaxEntries {
		return "", fail("update_archive_limit")
	}
	var candidate *zip.File
	for _, entry := range archive.File {
		if entry.FileInfo().IsDir() || !programEntry(entry.Name) {
			continue
		}
		if candidate != nil {
			return "", fail("update_archive_program")
		}
		candidate = entry
	}
	if candidate == nil {
		return "", fail("update_archive_program")
	}
	if candidate.Flags&1 != 0 ||
		(candidate.Method != zip.Store && candidate.Method != zip.Deflate) {
		return "", fail("update_zip_unsupported")
	}
	reader, err := candidate.Open()
	if err != nil {
		return "", fail("update_archive_invalid")
	}
	defer reader.Close()
	return copyProgram(reader, output, int64(candidate.UncompressedSize64), limit)
}

// unpackTar is updatePackage._untar.
func unpackTar(source io.Reader, output *os.File, limit int64) (string, error) {
	compressed, err := gzip.NewReader(source)
	if err != nil {
		return "", fail("update_archive_invalid")
	}
	defer compressed.Close()
	budget := &readBudget{source: compressed, remaining: limit + payloadMetadata}
	archive := tar.NewReader(budget)
	digest := ""
	entries := 0
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fail("update_archive_invalid")
		}
		entries++
		if entries > payloadMaxEntries {
			return "", fail("update_archive_limit")
		}
		if header.Typeflag != tar.TypeReg || !programEntry(header.Name) {
			continue
		}
		if digest != "" {
			return "", fail("update_archive_program")
		}
		if digest, err = copyProgram(archive, output, header.Size, limit); err != nil {
			return "", err
		}
	}
	// tar stops at its end marker; drain the gzip trailer so corruption is seen.
	if _, err := io.Copy(io.Discard, budget); err != nil {
		return "", fail("update_archive_invalid")
	}
	if digest == "" {
		return "", fail("update_archive_program")
	}
	return digest, nil
}

// readBudget bounds how much expanded archive data is read.
type readBudget struct {
	source    io.Reader
	remaining int64
}

func (r *readBudget) Read(p []byte) (int, error) {
	limit := r.remaining + 1
	if int64(len(p)) > limit {
		p = p[:limit]
	}
	read, err := r.source.Read(p)
	r.remaining -= int64(read)
	if r.remaining < 0 {
		return read, fail("update_archive_limit")
	}
	return read, err
}

// Download streams one release into uploadPath, enforcing the declared size and
// returning the payload digest. A short or oversized body is a failure.
func (s *Service) Download(ctx context.Context, endpoint, uploadPath string, limit int64, progress func(float64)) (string, error) {
	return s.download(ctx, endpoint, uploadPath, limit, func(loaded, total int64) {
		if progress != nil && total > 0 {
			progress(float64(loaded) / float64(total))
		}
	})
}

func (s *Service) download(ctx context.Context, endpoint, uploadPath string, limit int64, progress func(int64, int64)) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", &Error{Key: "update_source_unreachable"}
	}
	request.Header.Set("User-Agent", "opensync-Updater/1.0")
	response, err := s.client().Do(request)
	if err != nil {
		return "", fail("update_download_failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fail("update_download_failed")
	}
	total := response.ContentLength
	if total > limit {
		return "", fail("update_size")
	}
	target, err := os.OpenFile(uploadPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fail("update_stage_failed")
	}
	hash := sha256.New()
	writer := io.MultiWriter(target, hash)
	var downloaded int64
	buffer := make([]byte, payloadChunk)
	for {
		read, readErr := response.Body.Read(buffer)
		if read > 0 {
			downloaded += int64(read)
			if downloaded > limit {
				_ = target.Close()
				return "", fail("update_size")
			}
			if _, writeErr := writer.Write(buffer[:read]); writeErr != nil {
				_ = target.Close()
				return "", fail("update_write_failed")
			}
			if progress != nil {
				progress(downloaded, total)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = target.Close()
			return "", fail("update_download_failed")
		}
	}
	if err := target.Close(); err != nil {
		return "", fail("update_write_failed")
	}
	if downloaded <= 0 {
		return "", fail("update_size")
	}
	if total > 0 && downloaded != total {
		return "", fail("update_download_failed")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
