package storage

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// LocalDriver addresses one directory subtree on this machine. Every operation
// stays inside Root and outside the protected application trees.
type LocalDriver struct {
	root     string
	boundary *Boundary
}

// NewLocalDriver opens a local mount.
func NewLocalDriver(config Config) (*LocalDriver, error) {
	root := config.String("root_path", "path")
	if root == "" {
		return nil, errors.New("local root_path is required")
	}
	return newLocalDriver(root, DefaultBoundary())
}

func newLocalDriver(root string, boundary *Boundary) (*LocalDriver, error) {
	resolved := CanonicalPath(root)
	if err := boundary.Check(resolved, false); err != nil {
		return nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return nil, errors.New("local root_path must be an existing directory")
	}
	return &LocalDriver{root: resolved, boundary: boundary}, nil
}

// Type reports the driver type stored on the mount.
func (d *LocalDriver) Type() string { return "local" }

// Capabilities reports random read support for range copies.
func (d *LocalDriver) Capabilities() Capabilities {
	return Capabilities{SupportsRandomRead: true}
}

// Root is the resolved mount root.
func (d *LocalDriver) Root() string { return d.root }

// Resolve maps a virtual path to a local path, refusing traversal, symlink
// escapes and protected trees.
func (d *LocalDriver) Resolve(path string, allowRoot bool) (string, error) {
	for _, part := range strings.Split(strings.ReplaceAll(path, "\\", "/"), "/") {
		if part == ".." {
			return "", &PathError{Key: "local_path_protected"}
		}
	}
	normalized, err := NormalizePath(path, allowRoot)
	if err != nil {
		return "", err
	}
	relative := strings.TrimPrefix(normalized, "/")
	if runtime.GOOS == "windows" && relative != "" {
		for _, part := range strings.Split(filepath.FromSlash(relative), string(filepath.Separator)) {
			if err := validateWindowsComponent(part); err != nil {
				return "", err
			}
		}
	}
	candidate := filepath.Join(d.root, filepath.FromSlash(relative))
	if !within(candidate, d.root) {
		return "", &PathError{Key: "local_path_protected"}
	}
	if err := d.boundary.Check(candidate, false); err != nil {
		return "", err
	}
	if resolved := CanonicalPath(candidate); !within(resolved, d.root) {
		return "", &PathError{Key: "local_path_protected"}
	} else if err := d.boundary.Check(resolved, false); err != nil {
		return "", err
	}
	return candidate, nil
}

func validateWindowsComponent(component string) error {
	if component == "" || strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
		return errorf("%w: invalid Windows local file name", ErrInvalidName)
	}
	if strings.ContainsAny(component, "<>:\"|?*") {
		return errorf("%w: invalid Windows local file name", ErrInvalidName)
	}
	for i := 0; i < len(component); i++ {
		if component[i] < 32 {
			return errorf("%w: invalid Windows local file name", ErrInvalidName)
		}
	}
	if isReservedWindowsName(component) {
		return errorf("%w: reserved Windows local file name", ErrInvalidName)
	}
	return nil
}

func isReservedWindowsName(component string) bool {
	base := strings.ToUpper(component)
	if index := strings.IndexByte(base, '.'); index >= 0 {
		base = base[:index]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

// checkEntry rejects symlinks, special files and multiply linked regular files,
// so one mount can never alias data outside its own tree.
func checkEntry(info fs.FileInfo) error {
	mode := info.Mode()
	if mode&fs.ModeSymlink != 0 {
		return &PathError{Key: "local_path_protected"}
	}
	if mode.IsDir() {
		return nil
	}
	if !mode.IsRegular() {
		return &PathError{Key: "local_path_protected"}
	}
	if links, ok := hardLinkCount(info); ok && links != 1 {
		return &PathError{Key: "local_path_protected"}
	}
	return nil
}

// List returns one directory, sorted like the frozen driver.
func (d *LocalDriver) List(ctx context.Context, path string, details bool) ([]Entry, error) {
	if err := CheckCancel(ctx); err != nil {
		return nil, err
	}
	target, err := d.Resolve(path, true)
	if err != nil {
		return nil, err
	}
	rows, err := os.ReadDir(target)
	if err != nil {
		return nil, mapFSError(err)
	}
	out := make([]Entry, 0, len(rows))
	for _, row := range rows {
		if err := CheckCancel(ctx); err != nil {
			return nil, err
		}
		child := filepath.Join(target, row.Name())
		if d.boundary.Check(child, false) != nil {
			continue
		}
		info, err := row.Info()
		if err != nil {
			continue
		}
		if checkEntry(info) != nil {
			continue
		}
		entry := Entry{Name: row.Name(), IsDir: info.IsDir()}
		if !entry.IsDir {
			size := info.Size()
			entry.Size = &size
		}
		if details {
			entry.ModifiedAt = timePtr(info.ModTime())
			entry.Fingerprint = d.fingerprint(info)
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (d *LocalDriver) fingerprint(info fs.FileInfo) string {
	device, inode := deviceInode(info)
	return FileFingerprint("local", device, inode, info.ModTime().UnixNano())
}

// FileMetadata describes one regular file.
func (d *LocalDriver) FileMetadata(ctx context.Context, path string) (Entry, error) {
	if err := CheckCancel(ctx); err != nil {
		return Entry{}, err
	}
	target, err := d.Resolve(path, false)
	if err != nil {
		return Entry{}, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		return Entry{}, mapFSError(err)
	}
	if err := checkEntry(info); err != nil {
		return Entry{}, err
	}
	if info.IsDir() {
		return Entry{}, ErrIsDir
	}
	size := info.Size()
	return Entry{
		Name:        filepath.Base(target),
		Size:        &size,
		ModifiedAt:  timePtr(info.ModTime()),
		Fingerprint: d.fingerprint(info),
	}, nil
}

// Mkdir creates the directory and any missing parents inside the mount.
func (d *LocalDriver) Mkdir(ctx context.Context, path string) error {
	if err := CheckCancel(ctx); err != nil {
		return err
	}
	target, err := d.Resolve(path, true)
	if err != nil {
		return err
	}
	if err := d.boundary.Check(target, true); err != nil {
		return err
	}
	if info, statErr := os.Lstat(target); statErr == nil && !info.IsDir() {
		return ErrNotDir
	}
	return mapFSError(os.MkdirAll(target, 0o777))
}

// Delete removes a file or a whole subtree.
func (d *LocalDriver) Delete(ctx context.Context, path string) error {
	if err := CheckCancel(ctx); err != nil {
		return err
	}
	target, err := d.Resolve(path, false)
	if err != nil {
		return err
	}
	if err := d.boundary.Check(target, true); err != nil {
		return err
	}
	return d.removeTree(ctx, target)
}

func (d *LocalDriver) removeTree(ctx context.Context, target string) error {
	if err := CheckCancel(ctx); err != nil {
		return err
	}
	info, err := os.Lstat(target)
	if err != nil {
		return mapFSError(err)
	}
	if err := checkEntry(info); err != nil {
		return err
	}
	if !info.IsDir() {
		return mapFSError(os.Remove(target))
	}
	children, err := os.ReadDir(target)
	if err != nil {
		return mapFSError(err)
	}
	for _, child := range children {
		if err := d.removeTree(ctx, filepath.Join(target, child.Name())); err != nil {
			return err
		}
	}
	return mapFSError(os.Remove(target))
}

// Download streams one file to target.
func (d *LocalDriver) Download(ctx context.Context, path string, target io.Writer, progress Progress) error {
	source, err := d.openRegular(ctx, path)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	var done int64
	buffer := make([]byte, 1024*1024)
	for {
		if err := CheckCancel(ctx); err != nil {
			return err
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			if _, writeErr := target.Write(buffer[:read]); writeErr != nil {
				return writeErr
			}
			done += int64(read)
			progress.report(done, size)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if done != size {
		return errors.New("local file changed during download")
	}
	if progress != nil && size == 0 {
		progress(1)
	}
	return nil
}

// ReadRange returns length bytes at offset, for range copies.
func (d *LocalDriver) ReadRange(ctx context.Context, path string, offset, length int64) ([]byte, error) {
	if err := CheckCancel(ctx); err != nil {
		return nil, err
	}
	source, err := d.openRegular(ctx, path)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	if _, err := source.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	buffer := make([]byte, length)
	read, err := io.ReadFull(source, buffer)
	if err != nil && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	if int64(read) != length {
		return nil, errors.New("source file changed during range read")
	}
	return buffer, CheckCancel(ctx)
}

func (d *LocalDriver) openRegular(ctx context.Context, path string) (*os.File, error) {
	if err := CheckCancel(ctx); err != nil {
		return nil, err
	}
	target, err := d.Resolve(path, false)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		return nil, mapFSError(err)
	}
	if err := checkEntry(info); err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, ErrIsDir
	}
	handle, err := os.Open(target)
	if err != nil {
		return nil, mapFSError(err)
	}
	opened, err := handle.Stat()
	if err != nil {
		handle.Close()
		return nil, err
	}
	if err := checkEntry(opened); err != nil {
		handle.Close()
		return nil, err
	}
	return handle, nil
}

// Upload publishes a complete file: the stream lands in a staging name and is
// renamed into place only after the whole source was accepted.
func (d *LocalDriver) Upload(ctx context.Context, path string, source io.Reader, size *int64, progress Progress) (bool, error) {
	destination, err := d.Resolve(path, false)
	if err != nil {
		return false, err
	}
	if err := d.Mkdir(ctx, virtualDir(path)); err != nil && !errors.Is(err, ErrIsDir) {
		return false, err
	}
	if info, statErr := os.Lstat(destination); statErr == nil {
		if err := checkEntry(info); err != nil {
			return false, err
		}
		if info.IsDir() {
			return false, ErrIsDir
		}
	}
	directory := filepath.Dir(destination)
	temporary := filepath.Join(directory, TempName(""))
	handle, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return false, mapFSError(err)
	}
	var written int64
	buffer := make([]byte, 1024*1024)
	for {
		if err := CheckCancel(ctx); err != nil {
			handle.Close()
			os.Remove(temporary)
			return false, err
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			if _, writeErr := handle.Write(buffer[:read]); writeErr != nil {
				handle.Close()
				os.Remove(temporary)
				return false, writeErr
			}
			written += int64(read)
			if size != nil {
				progress.report(written, *size)
			} else {
				progress.report(written, 0)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			handle.Close()
			os.Remove(temporary)
			return false, readErr
		}
	}
	if size != nil && written != *size {
		handle.Close()
		os.Remove(temporary)
		return false, errors.New("source stream ended before the expected file size")
	}
	if err := handle.Close(); err != nil {
		os.Remove(temporary)
		return false, err
	}
	if err := CheckCancel(ctx); err != nil {
		os.Remove(temporary)
		return false, err
	}
	if err := os.Rename(temporary, destination); err != nil {
		os.Remove(temporary)
		return false, mapFSError(err)
	}
	if progress != nil && size != nil && *size == 0 {
		progress(1)
	}
	return false, nil
}

// CopyTo copies one file inside this mount, preserving mode and timestamps.
func (d *LocalDriver) CopyTo(ctx context.Context, destination Driver, sourcePath, destinationPath string, size *int64, progress Progress) error {
	source, err := d.openRegular(ctx, sourcePath)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	value := info.Size()
	if size != nil {
		value = *size
	}
	target, err := d.Resolve(destinationPath, false)
	if err != nil {
		return err
	}
	if err := d.Mkdir(ctx, virtualDir(destinationPath)); err != nil && !errors.Is(err, ErrIsDir) {
		return err
	}
	temporary := filepath.Join(filepath.Dir(target), TempName(""))
	handle, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return mapFSError(err)
	}
	buffer := make([]byte, 1024*1024)
	var written int64
	for {
		if err := CheckCancel(ctx); err != nil {
			handle.Close()
			os.Remove(temporary)
			return err
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			if _, writeErr := handle.Write(buffer[:read]); writeErr != nil {
				handle.Close()
				os.Remove(temporary)
				return writeErr
			}
			written += int64(read)
			progress.report(written, value)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			handle.Close()
			os.Remove(temporary)
			return readErr
		}
	}
	if written != value {
		handle.Close()
		os.Remove(temporary)
		return errors.New("source stream ended before the expected file size")
	}
	copyFileStat(handle, info)
	if err := handle.Close(); err != nil {
		os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, target); err != nil {
		os.Remove(temporary)
		return mapFSError(err)
	}
	return nil
}

func virtualDir(path string) string {
	parent, _ := SplitPath(path)
	return parent
}

func timePtr(value time.Time) *time.Time { return &value }

// mapFSError keeps errors.Is(err, fs.ErrNotExist) usable by callers.
func mapFSError(err error) error {
	if err == nil {
		return nil
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		switch {
		case errors.Is(pathErr.Err, fs.ErrNotExist):
			return errorf("%w: %s", fs.ErrNotExist, pathErr.Path)
		case errors.Is(pathErr.Err, fs.ErrPermission):
			return &PathError{Key: "local_path_protected"}
		}
		return errorf("%w", pathErr.Err)
	}
	return err
}
