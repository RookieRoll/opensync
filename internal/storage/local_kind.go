package storage

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

// EntryKind probes one component with a stat, so a missing path is
// distinguishable from a failed query without listing the parent.
func (d *LocalDriver) EntryKind(ctx context.Context, path string) (Kind, error) {
	if err := CheckCancel(ctx); err != nil {
		return KindMissing, err
	}
	normalized, err := NormalizePath(path, false)
	if err != nil {
		return KindMissing, err
	}
	target, err := d.Resolve(normalized, false)
	if err != nil {
		if errors.Is(err, ErrInvalidName) {
			return KindMissing, nil
		}
		return KindMissing, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENAMETOOLONG) ||
			strings.Contains(strings.ToLower(err.Error()), "filename or extension is too long") ||
			strings.Contains(strings.ToLower(err.Error()), "filename too long") {
			// A logical name may be valid in an encrypted backup yet impossible
			// as the alternate clear directory spelling on this filesystem.
			return KindMissing, nil
		}
		return KindMissing, mapFSError(err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return KindMissing, nil
	}
	if info.IsDir() {
		return KindDir, nil
	}
	return KindFile, nil
}
