// Package storage is the Go peer of the frozen Python storage layer: one driver
// contract for local, FTP, SFTP, SMB, Aliyun Drive and crypt views, the driver
// registry, the virtual path rules and the cross-driver transfer helper.
//
// Drivers never hold a database transaction: the caller owns persistence and
// only sees finished operations. Every stream accepts a context so a cancelled
// transfer unwinds without publishing a partial destination.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"
)

// Driver contract for physical storage and virtual mounts.
//
// Drivers implement list/mkdir/delete plus sequential download-to-writer and
// upload-from-reader. Read bounded chunks until EOF (short reads are valid),
// propagate cancellation, and only publish a complete destination. Cross-driver
// copies then work through StreamTransfer without pairwise adapters.
type Driver interface {
	// Type is the driver type recorded on a mount ("local", "ftp", "sftp",
	// "smb", "aliyun", "crypt").
	Type() string
	List(ctx context.Context, path string, details bool) ([]Entry, error)
	Mkdir(ctx context.Context, path string) error
	Delete(ctx context.Context, path string) error
	Download(ctx context.Context, path string, target io.Writer, progress Progress) error
	// Upload streams source into path and reports whether a backend confirmed a
	// cloud-side copy (RAPID_UPLOAD) instead of transferring the bytes.
	Upload(ctx context.Context, path string, source io.Reader, size *int64, progress Progress) (rapidUpload bool, err error)
	FileMetadata(ctx context.Context, path string) (Entry, error)
	EntryKind(ctx context.Context, path string) (Kind, error)
}

// Kind distinguishes a file from a directory; KindMissing means the component
// does not exist.
type Kind int

const (
	KindMissing Kind = iota
	KindFile
	KindDir
)

// Progress reports a transfer fraction in [0,1].
type Progress func(fraction float64)

func (p Progress) report(done, total int64) {
	if p == nil {
		return
	}
	if total > 0 {
		p(float64(done) / float64(total))
		return
	}
	p(1)
}

// Entry is one listed child. Size is nil for directories.
type Entry struct {
	Name          string
	IsDir         bool
	Size          *int64
	ModifiedAt    *time.Time
	CreatedAt     *time.Time
	Fingerprint   string
	SHA1          string
	ContentHashes map[string]string
	RapidUpload   bool
}

// Copy returns a shallow copy so callers cannot mutate a driver's cache.
func (e Entry) Copy() Entry {
	out := e
	if e.Size != nil {
		size := *e.Size
		out.Size = &size
	}
	return out
}

// SizeOrZero is the plain size used by AList-shaped responses.
func (e Entry) SizeOrZero() int64 {
	if e.Size == nil {
		return 0
	}
	return *e.Size
}

// RandomReader is implemented by drivers that can serve byte ranges.
type RandomReader interface {
	ReadRange(ctx context.Context, path string, offset, length int64) ([]byte, error)
}

// CreateOnly is implemented by drivers that can refuse to overwrite.
type CreateOnly interface {
	UploadNew(ctx context.Context, path string, source io.Reader, size *int64, progress Progress) (rapidUpload bool, err error)
}

// Relocator is implemented by a backend with a native move or rename.
type Relocator interface {
	Move(ctx context.Context, sourcePath, destinationPath string, size *int64, progress Progress) error
	Rename(ctx context.Context, path, name string) error
}

// Capabilities describes optional driver behavior the service layer needs.
type Capabilities struct {
	SupportsRandomRead bool
	AllowRapidUpload   bool
	RequiresVerifiedEOF bool
	NativeRelocate     bool
}

// EntryKind probes one component, distinguishing a missing path from a failed
// query. It relies only on list semantics so drivers inherit it.
func EntryKind(ctx context.Context, driver Driver, path string) (Kind, error) {
	normalized, err := NormalizePath(path, false)
	if err != nil {
		return KindMissing, err
	}
	if _, err := driver.FileMetadata(ctx, normalized); err == nil {
		return KindFile, nil
	} else if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrIsDir) {
		if errors.Is(err, ErrNotDir) {
			return KindMissing, nil
		}
		return KindMissing, err
	}
	parent, name := SplitPath(normalized)
	entries, err := driver.List(ctx, parent, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNotDir) {
			return KindMissing, nil
		}
		return KindMissing, err
	}
	for _, entry := range entries {
		if entry.Name == name {
			if entry.IsDir {
				return KindDir, nil
			}
			return KindFile, nil
		}
	}
	return KindMissing, nil
}

// ListFiltered lists matching entries; drivers may filter before metadata.
func ListFiltered(ctx context.Context, driver Driver, path string, include func(name string, isDir bool) bool, details bool) ([]Entry, error) {
	entries, err := driver.List(ctx, path, details)
	if err != nil {
		return nil, err
	}
	if include == nil {
		return entries, nil
	}
	out := entries[:0]
	for _, entry := range entries {
		if include(entry.Name, entry.IsDir) {
			out = append(out, entry)
		}
	}
	return out, nil
}

// Service errors. Callers branch with errors.Is.
var (
	// ErrNotImplemented reports a driver method that is deliberately absent.
	ErrNotImplemented = errors.New("not implemented")
	// ErrCancelled reports an in-flight transfer that a caller cancelled.
	ErrCancelled = errors.New("transfer cancelled")
	// ErrIsDir reports a directory where a file was required.
	ErrIsDir = errors.New("is a directory")
	// ErrNotDir reports a non-directory where a directory was required.
	ErrNotDir = errors.New("not a directory")
	// ErrPathDenied reports a path outside the mount or inside a protected tree.
	ErrPathDenied = errors.New("local_path_protected")
	// ErrInvalidName reports a name the target filesystem cannot address.
	ErrInvalidName = errors.New("invalid file name")
)

// PathError keeps the frozen message key for a denied local path.
type PathError struct{ Key string }

func (e *PathError) Error() string { return e.Key }

// Unwrap lets errors.Is(err, ErrPathDenied) match every protected-path failure.
func (e *PathError) Unwrap() error { return ErrPathDenied }

// CheckCancel reports a cancelled context as ErrCancelled.
func CheckCancel(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w", ErrCancelled)
	}
	return nil
}

func errorf(format string, args ...any) error { return fmt.Errorf(format, args...) }
