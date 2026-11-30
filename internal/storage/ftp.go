package storage

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"io/fs"
	"net"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"
)

// FTPDriver addresses one FTP or explicit-FTPS account. Connections are opened
// per operation and closed afterwards, so a cancelled transfer never leaves a
// stale control channel behind.
type FTPDriver struct {
	address  string
	root     string
	username string
	password string
	tls      bool
	passive  bool
	timeout  time.Duration
	dialer   net.Dialer
	mutex    sync.Mutex
}

// NewFTPDriver opens an FTP mount.
func NewFTPDriver(config Config) (*FTPDriver, error) {
	host := config.String("host")
	if host == "" {
		return nil, errors.New("ftp host is required")
	}
	port := config.PositiveInt(21, "port")
	username := config.String("username")
	if username == "" {
		username = "anonymous"
	}
	timeout := time.Duration(config.PositiveInt(60, "timeout")) * time.Second
	if timeout <= 0 {
		return nil, errors.New("ftp timeout must be greater than zero")
	}
	root, err := NormalizePath(config.String("root_path"), true)
	if err != nil {
		return nil, err
	}
	return &FTPDriver{
		address:  net.JoinHostPort(host, strconv.Itoa(port)),
		root:     root,
		username: username,
		password: config.String("password"),
		tls:      config.Bool("tls"),
		passive:  !config.Has("passive") || config.Bool("passive"),
		timeout:  timeout,
	}, nil
}

// Type reports the driver type stored on the mount.
func (d *FTPDriver) Type() string { return "ftp" }

// Capabilities reports the frozen FTP constraints.
func (d *FTPDriver) Capabilities() Capabilities { return Capabilities{AllowRapidUpload: true} }

func (d *FTPDriver) path(value string) (string, error) {
	normalized, err := NormalizePath(value, true)
	if err != nil {
		return "", err
	}
	return path.Join(d.root, normalized), nil
}

func (d *FTPDriver) connect(ctx context.Context) (*ftp.ServerConn, error) {
	if err := CheckCancel(ctx); err != nil {
		return nil, err
	}
	options := []ftp.DialOption{
		ftp.DialWithTimeout(d.timeout),
		ftp.DialWithContext(ctx),
	}
	if d.tls {
		host, _, _ := net.SplitHostPort(d.address)
		options = append(options, ftp.DialWithExplicitTLS(&tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		}))
	}
	connection, err := ftp.Dial(d.address, options...)
	if err != nil {
		return nil, errorf("ftp connect failed: %w", err)
	}
	if err := connection.Login(d.username, d.password); err != nil {
		connection.Quit()
		return nil, errorf("ftp login failed: %w", err)
	}
	if !d.passive {
		if err := connection.Type(ftp.TransferTypeBinary); err != nil {
			connection.Quit()
			return nil, err
		}
	}
	return connection, nil
}

// List returns one directory with the server's own size and time facts.
func (d *FTPDriver) List(ctx context.Context, value string, details bool) ([]Entry, error) {
	target, err := d.path(value)
	if err != nil {
		return nil, err
	}
	connection, err := d.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer connection.Quit()
	rows, err := connection.List(target)
	if err != nil {
		return nil, mapFTPError(err, value)
	}
	out := make([]Entry, 0, len(rows))
	for _, row := range rows {
		if err := CheckCancel(ctx); err != nil {
			return nil, err
		}
		if row.Name == "." || row.Name == ".." || row.Name == "" {
			continue
		}
		isDir := row.Type == ftp.EntryTypeFolder || row.Type == ftp.EntryTypeLink
		entry := Entry{Name: row.Name, IsDir: isDir}
		if !isDir {
			size := int64(row.Size)
			entry.Size = &size
		}
		if details {
			modified := row.Time
			entry.ModifiedAt = &modified
			// The frozen driver fingerprints MLST unique/modify facts that a
			// LIST response does not carry; size and mtime are the stable
			// substitutes available here.
			entry.Fingerprint = FileFingerprint("ftp", int64(row.Size), modified.UTC().Format(time.RFC3339Nano))
		}
		out = append(out, entry)
	}
	return out, nil
}

// Mkdir creates one directory on the server.
func (d *FTPDriver) Mkdir(ctx context.Context, value string) error {
	target, err := d.path(value)
	if err != nil {
		return err
	}
	connection, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer connection.Quit()
	if err := connection.MakeDir(target); err != nil {
		if kind, kindErr := d.EntryKind(ctx, value); kindErr == nil && kind == KindDir {
			return nil
		}
		return mapFTPError(err, value)
	}
	return nil
}

// Delete removes a file or a whole directory tree.
func (d *FTPDriver) Delete(ctx context.Context, value string) error {
	target, err := d.path(value)
	if err != nil {
		return err
	}
	kind, err := d.EntryKind(ctx, value)
	if err != nil {
		return err
	}
	if kind == KindMissing {
		return errorf("%w: %s", fs.ErrNotExist, value)
	}
	connection, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer connection.Quit()
	if kind == KindFile {
		return mapFTPError(connection.Delete(target), value)
	}
	if err := connection.RemoveDirRecur(target); err != nil {
		return mapFTPError(err, value)
	}
	return CheckCancel(ctx)
}

// Download streams one file. FTP cannot be interrupted mid-transfer, so the
// context is checked around every chunk and the connection is dropped on error.
func (d *FTPDriver) Download(ctx context.Context, value string, target io.Writer, progress Progress) error {
	source, err := d.path(value)
	if err != nil {
		return err
	}
	connection, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer connection.Quit()
	stream, err := connection.Retr(source)
	if err != nil {
		return mapFTPError(err, value)
	}
	defer stream.Close()
	var total int64
	if size, sizeErr := connection.FileSize(source); sizeErr == nil {
		total = int64(size)
	}
	buffer := make([]byte, 1024*1024)
	var done int64
	for {
		if err := CheckCancel(ctx); err != nil {
			return err
		}
		read, readErr := stream.Read(buffer)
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
	if total > 0 && done != total {
		return errors.New("ftp download ended before the expected file size")
	}
	return nil
}

// Upload streams one file to the server.
func (d *FTPDriver) Upload(ctx context.Context, value string, source io.Reader, size *int64, progress Progress) (bool, error) {
	target, err := d.path(value)
	if err != nil {
		return false, err
	}
	connection, err := d.connect(ctx)
	if err != nil {
		return false, err
	}
	defer connection.Quit()
	// Upload supports missing parent directories on every backing driver.
	if parent := path.Dir(target); parent != "" && parent != "/" {
		if err := d.ensureDir(connection, parent); err != nil {
			return false, err
		}
	}
	total := int64(0)
	if size != nil {
		total = *size
	}
	reader := &countingReader{reader: source, ctx: ctx, progress: progress, total: total}
	if err := connection.Stor(target, reader); err != nil {
		return false, mapFTPError(err, value)
	}
	if size != nil && reader.written != *size {
		return false, errors.New("source stream ended before the expected file size")
	}
	return false, nil
}

// Rename renames one entry through the native FTP rename.
func (d *FTPDriver) Rename(ctx context.Context, value, name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	parent, _ := SplitPath(value)
	target, err := ChildPath(parent, name)
	if err != nil {
		return err
	}
	source, err := d.path(value)
	if err != nil {
		return err
	}
	destination, err := d.path(target)
	if err != nil {
		return err
	}
	connection, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer connection.Quit()
	if err := connection.Rename(source, destination); err != nil {
		return mapFTPError(err, value)
	}
	return nil
}

// Move relocates one entry through the native FTP rename.
func (d *FTPDriver) Move(ctx context.Context, sourcePath, destinationPath string, size *int64, progress Progress) error {
	source, err := d.path(sourcePath)
	if err != nil {
		return err
	}
	destination, err := d.path(destinationPath)
	if err != nil {
		return err
	}
	connection, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer connection.Quit()
	if parent := path.Dir(destination); parent != "" && parent != "/" {
		if err := d.ensureDir(connection, parent); err != nil {
			return err
		}
	}
	if err := connection.Rename(source, destination); err != nil {
		return mapFTPError(err, destinationPath)
	}
	return nil
}

// FileMetadata describes one file on the server.
func (d *FTPDriver) FileMetadata(ctx context.Context, value string) (Entry, error) {
	target, err := d.path(value)
	if err != nil {
		return Entry{}, err
	}
	connection, err := d.connect(ctx)
	if err != nil {
		return Entry{}, err
	}
	defer connection.Quit()
	size, err := connection.FileSize(target)
	if err != nil {
		if kind, kindErr := d.EntryKind(ctx, value); kindErr == nil && kind == KindDir {
			return Entry{}, ErrIsDir
		}
		return Entry{}, mapFTPError(err, value)
	}
	entry := Entry{Name: nameOf(value)}
	value64 := int64(size)
	entry.Size = &value64
	if modified, err := connection.GetTime(target); err == nil {
		entry.ModifiedAt = &modified
		entry.Fingerprint = FileFingerprint("ftp", value64, modified.UTC().Format(time.RFC3339Nano))
	}
	return entry, nil
}

// EntryKind probes one component without downloading it.
func (d *FTPDriver) EntryKind(ctx context.Context, value string) (Kind, error) {
	normalized, err := NormalizePath(value, false)
	if err != nil {
		return KindMissing, err
	}
	target, err := d.path(normalized)
	if err != nil {
		return KindMissing, err
	}
	connection, err := d.connect(ctx)
	if err != nil {
		return KindMissing, err
	}
	defer connection.Quit()
	if _, err := connection.FileSize(target); err == nil {
		return KindFile, nil
	}
	parent, name := SplitPath(normalized)
	rows, err := d.List(ctx, parent, false)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such file") {
			return KindMissing, nil
		}
		return KindMissing, err
	}
	for _, row := range rows {
		if row.Name == name {
			if row.IsDir {
				return KindDir, nil
			}
			return KindFile, nil
		}
	}
	return KindMissing, nil
}

// ensureDir creates every missing component of target on one connection.
func (d *FTPDriver) ensureDir(connection *ftp.ServerConn, target string) error {
	normalized := path.Clean("/" + strings.TrimPrefix(target, "/"))
	current := ""
	for _, part := range strings.Split(strings.TrimPrefix(normalized, "/"), "/") {
		if part == "" {
			continue
		}
		current += "/" + part
		if err := connection.MakeDir(current); err != nil {
			// A pre-existing directory answers 550 too; only a real failure of the
			// change-directory probe is propagated.
			if changeErr := connection.ChangeDir(current); changeErr != nil {
				return mapFTPError(err, current)
			}
			if backErr := connection.ChangeDir("/"); backErr != nil {
				return mapFTPError(backErr, current)
			}
		}
	}
	return nil
}

type countingReader struct {
	reader   io.Reader
	ctx      context.Context
	progress Progress
	total    int64
	written  int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	if err := CheckCancel(r.ctx); err != nil {
		return 0, err
	}
	read, err := r.reader.Read(p)
	if read > 0 {
		r.written += int64(read)
		r.progress.report(r.written, r.total)
	}
	return read, err
}

func nameOf(value string) string {
	_, name := SplitPath(value)
	return name
}

// mapFTPError keeps missing-path detection usable by callers.
func mapFTPError(err error, value string) error {
	if err == nil {
		return nil
	}
	text := strings.ToLower(err.Error())
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrCancelled) {
		return ErrCancelled
	}
	if strings.Contains(text, "550") || strings.Contains(text, "no such file") || strings.Contains(text, "not found") {
		return errorf("%w: %s", fs.ErrNotExist, value)
	}
	if strings.Contains(text, "530") || strings.Contains(text, "not logged in") {
		return errorf("%w: ftp authentication failed", fs.ErrPermission)
	}
	return err
}
