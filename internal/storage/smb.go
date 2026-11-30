package storage

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudsoda/go-smb2"
)

// SMBDriver addresses one shared folder on an SMB server.
type SMBDriver struct {
	address  string
	share    string
	root     string
	username string
	password string
	domain   string
	timeout  time.Duration

	mutex    sync.Mutex
	session  *smb2.Session
	shareFS  *smb2.Share
}

// NewSMBDriver opens an SMB mount.
func NewSMBDriver(config Config) (*SMBDriver, error) {
	host := config.String("host", "server")
	if host == "" {
		return nil, errors.New("smb server is required")
	}
	share := strings.Trim(config.String("share"), " \\/")
	if share == "" {
		return nil, errors.New("smb share is required")
	}
	root, err := NormalizePath(config.String("root_path"), true)
	if err != nil {
		return nil, err
	}
	return &SMBDriver{
		address:  net.JoinHostPort(host, strconv.Itoa(config.Int(445, "port"))),
		share:    share,
		root:     root,
		username: config.String("username"),
		password: config.String("password"),
		domain:   config.String("domain"),
		timeout:  time.Duration(config.Int(60, "timeout")) * time.Second,
	}, nil
}

// Type reports the driver type stored on the mount.
func (d *SMBDriver) Type() string { return "smb" }

// Capabilities reports random read support for range copies.
func (d *SMBDriver) Capabilities() Capabilities {
	return Capabilities{SupportsRandomRead: true}
}

func (d *SMBDriver) path(value string) (string, error) {
	normalized, err := NormalizePath(value, true)
	if err != nil {
		return "", err
	}
	joined := path.Join(d.root, normalized)
	return strings.TrimPrefix(joined, "/"), nil
}

func (d *SMBDriver) shareFor(ctx context.Context) (*smb2.Share, error) {
	if err := CheckCancel(ctx); err != nil {
		return nil, err
	}
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if d.shareFS != nil {
		return d.shareFS.WithContext(ctx), nil
	}
	dialer := &smb2.Dialer{Initiator: &smb2.NTLMInitiator{
		User:     d.username,
		Password: d.password,
		Domain:   d.domain,
	}}
	dialCtx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	session, err := dialer.Dial(dialCtx, d.address)
	if err != nil {
		return nil, errorf("smb connect failed: %w", err)
	}
	share, err := session.Mount(d.share)
	if err != nil {
		session.Logoff()
		return nil, errorf("smb mount failed: %w", err)
	}
	d.session, d.shareFS = session, share
	return share.WithContext(ctx), nil
}

func (d *SMBDriver) drop() {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if d.shareFS != nil {
		d.shareFS.Umount()
		d.shareFS = nil
	}
	if d.session != nil {
		d.session.Logoff()
		d.session = nil
	}
}

// Close releases the cached session.
func (d *SMBDriver) Close() error {
	d.drop()
	return nil
}

// List returns one directory.
func (d *SMBDriver) List(ctx context.Context, value string, details bool) ([]Entry, error) {
	target, err := d.path(value)
	if err != nil {
		return nil, err
	}
	share, err := d.shareFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := share.ReadDir(target)
	if err != nil {
		d.drop()
		return nil, mapRemoteError(err, value)
	}
	out := make([]Entry, 0, len(rows))
	for _, row := range rows {
		if err := CheckCancel(ctx); err != nil {
			return nil, err
		}
		entry := Entry{Name: row.Name(), IsDir: row.IsDir()}
		if !entry.IsDir {
			size := row.Size()
			entry.Size = &size
		}
		if details {
			modified := row.ModTime()
			entry.ModifiedAt = &modified
			entry.Fingerprint = FileFingerprint("smb", nil, modified.UnixNano())
		}
		out = append(out, entry)
	}
	return out, nil
}

// Mkdir creates the directory chain.
func (d *SMBDriver) Mkdir(ctx context.Context, value string) error {
	target, err := d.path(value)
	if err != nil {
		return err
	}
	share, err := d.shareFor(ctx)
	if err != nil {
		return err
	}
	if target == "" {
		return nil
	}
	if err := share.MkdirAll(target, 0o777); err != nil {
		d.drop()
		return mapRemoteError(err, value)
	}
	return nil
}

// Delete removes a file or a whole directory tree.
func (d *SMBDriver) Delete(ctx context.Context, value string) error {
	target, err := d.path(value)
	if err != nil {
		return err
	}
	if target == "" {
		return errors.New("a mounted storage root cannot be deleted by a job")
	}
	share, err := d.shareFor(ctx)
	if err != nil {
		return err
	}
	return d.removeTree(ctx, share, target, value)
}

func (d *SMBDriver) removeTree(ctx context.Context, share *smb2.Share, target, virtual string) error {
	if err := CheckCancel(ctx); err != nil {
		return err
	}
	info, err := share.Lstat(target)
	if err != nil {
		return mapRemoteError(err, virtual)
	}
	if !info.IsDir() {
		if err := share.Remove(target); err != nil {
			return mapRemoteError(err, virtual)
		}
		return nil
	}
	rows, err := share.ReadDir(target)
	if err != nil {
		return mapRemoteError(err, virtual)
	}
	for _, row := range rows {
		child := target + "/" + row.Name()
		if err := d.removeTree(ctx, share, child, virtual+"/"+row.Name()); err != nil {
			return err
		}
	}
	if err := share.Remove(target); err != nil {
		return mapRemoteError(err, virtual)
	}
	return nil
}

// Download streams one file.
func (d *SMBDriver) Download(ctx context.Context, value string, target io.Writer, progress Progress) error {
	source, err := d.path(value)
	if err != nil {
		return err
	}
	share, err := d.shareFor(ctx)
	if err != nil {
		return err
	}
	handle, err := share.Open(source)
	if err != nil {
		d.drop()
		return mapRemoteError(err, value)
	}
	defer handle.Close()
	info, err := handle.Stat()
	if err != nil {
		return err
	}
	total := info.Size()
	buffer := make([]byte, 1024*1024)
	var done int64
	for {
		if err := CheckCancel(ctx); err != nil {
			return err
		}
		read, readErr := handle.Read(buffer)
		if read > 0 {
			if _, writeErr := target.Write(buffer[:read]); writeErr != nil {
				return writeErr
			}
			done += int64(read)
			progress.report(done, total)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if done != total {
		return errors.New("smb file changed during download")
	}
	return nil
}

// ReadRange returns length bytes at offset.
func (d *SMBDriver) ReadRange(ctx context.Context, value string, offset, length int64) ([]byte, error) {
	if err := CheckCancel(ctx); err != nil {
		return nil, err
	}
	target, err := d.path(value)
	if err != nil {
		return nil, err
	}
	share, err := d.shareFor(ctx)
	if err != nil {
		return nil, err
	}
	handle, err := share.Open(target)
	if err != nil {
		d.drop()
		return nil, mapRemoteError(err, value)
	}
	defer handle.Close()
	buffer := make([]byte, length)
	read, err := handle.ReadAt(buffer, offset)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if int64(read) != length {
		return nil, errors.New("smb source file changed during range read")
	}
	return buffer, CheckCancel(ctx)
}

// Upload publishes a complete file through a staging name.
func (d *SMBDriver) Upload(ctx context.Context, value string, source io.Reader, size *int64, progress Progress) (bool, error) {
	target, err := d.path(value)
	if err != nil {
		return false, err
	}
	share, err := d.shareFor(ctx)
	if err != nil {
		return false, err
	}
	directory := path.Dir(target)
	if directory != "." && directory != "" {
		if err := share.MkdirAll(directory, 0o777); err != nil {
			d.drop()
			return false, mapRemoteError(err, value)
		}
	}
	temporary := path.Join(directory, TempName(""))
	handle, err := share.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		d.drop()
		return false, mapRemoteError(err, value)
	}
	total := int64(0)
	if size != nil {
		total = *size
	}
	buffer := make([]byte, 1024*1024)
	var written int64
	failed := false
	for {
		if err := CheckCancel(ctx); err != nil {
			failed = true
			break
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			if _, writeErr := handle.Write(buffer[:read]); writeErr != nil {
				failed = true
				break
			}
			written += int64(read)
			progress.report(written, total)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			failed = true
			break
		}
	}
	closeErr := handle.Close()
	if failed || closeErr != nil || (size != nil && written != *size) {
		share.Remove(temporary)
		if err := CheckCancel(ctx); err != nil {
			return false, err
		}
		return false, errors.New("source stream ended before the expected file size")
	}
	if err := share.Rename(temporary, target); err != nil {
		share.Remove(temporary)
		return false, mapRemoteError(err, value)
	}
	return false, nil
}

// FileMetadata describes one file.
func (d *SMBDriver) FileMetadata(ctx context.Context, value string) (Entry, error) {
	target, err := d.path(value)
	if err != nil {
		return Entry{}, err
	}
	share, err := d.shareFor(ctx)
	if err != nil {
		return Entry{}, err
	}
	info, err := share.Stat(target)
	if err != nil {
		d.drop()
		return Entry{}, mapRemoteError(err, value)
	}
	if info.IsDir() {
		return Entry{}, ErrIsDir
	}
	size := info.Size()
	modified := info.ModTime()
	return Entry{
		Name:        nameOf(value),
		Size:        &size,
		ModifiedAt:  &modified,
		Fingerprint: FileFingerprint("smb", nil, modified.UnixNano()),
	}, nil
}

// EntryKind probes one component.
func (d *SMBDriver) EntryKind(ctx context.Context, value string) (Kind, error) {
	normalized, err := NormalizePath(value, false)
	if err != nil {
		return KindMissing, err
	}
	target, err := d.path(normalized)
	if err != nil {
		return KindMissing, err
	}
	share, err := d.shareFor(ctx)
	if err != nil {
		return KindMissing, err
	}
	info, err := share.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return KindMissing, nil
		}
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "not found") || strings.Contains(message, "no such file") {
			return KindMissing, nil
		}
		return KindMissing, mapRemoteError(err, value)
	}
	if info.IsDir() {
		return KindDir, nil
	}
	return KindFile, nil
}
