package storage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"net"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// SFTPDriver addresses one SFTP account over SSH.
type SFTPDriver struct {
	address     string
	host        string
	root        string
	username    string
	password    string
	privateKey  string
	passphrase  string
	fingerprint string
	timeout     time.Duration

	mutex  sync.Mutex
	client *sftp.Client
	conn   *ssh.Client
}

// NewSFTPDriver opens an SFTP mount.
func NewSFTPDriver(config Config) (*SFTPDriver, error) {
	host := config.String("host")
	if host == "" {
		return nil, errors.New("sftp host is required")
	}
	username := config.String("username")
	if username == "" {
		return nil, errors.New("sftp username is required")
	}
	timeout := time.Duration(config.PositiveInt(30, "timeout")) * time.Second
	if timeout <= 0 {
		return nil, errors.New("SFTP timeout must be greater than zero")
	}
	fingerprint := strings.TrimSpace(config.String("host_key_fingerprint"))
	if fingerprint != "" && !strings.HasPrefix(fingerprint, "SHA256:") {
		return nil, errors.New("SFTP host_key_fingerprint must use SHA256 format")
	}
	root, err := NormalizePath(config.String("root_path"), true)
	if err != nil {
		return nil, err
	}
	driver := &SFTPDriver{
		address:     net.JoinHostPort(host, strconv.Itoa(config.Int(22, "port"))),
		host:        host,
		root:        root,
		username:    username,
		password:    config.String("password"),
		privateKey:  config.String("private_key"),
		passphrase:  config.String("private_key_passphrase"),
		fingerprint: fingerprint,
		timeout:     timeout,
	}
	if driver.password == "" && driver.privateKey == "" {
		return nil, errors.New("sftp password or private_key is required")
	}
	return driver, nil
}

// Type reports the driver type stored on the mount.
func (d *SFTPDriver) Type() string { return "sftp" }

// Capabilities reports random read support for range copies.
func (d *SFTPDriver) Capabilities() Capabilities {
	return Capabilities{SupportsRandomRead: true}
}

func (d *SFTPDriver) path(value string) (string, error) {
	normalized, err := NormalizePath(value, true)
	if err != nil {
		return "", err
	}
	return path.Join(d.root, normalized), nil
}

func (d *SFTPDriver) clientFor(ctx context.Context) (*sftp.Client, error) {
	if err := CheckCancel(ctx); err != nil {
		return nil, err
	}
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if d.client != nil {
		return d.client, nil
	}
	connection, err := d.dial(ctx)
	if err != nil {
		return nil, err
	}
	client, err := sftp.NewClient(connection)
	if err != nil {
		connection.Close()
		return nil, err
	}
	d.client, d.conn = client, connection
	return client, nil
}

func (d *SFTPDriver) dial(ctx context.Context) (*ssh.Client, error) {
	methods := make([]ssh.AuthMethod, 0, 2)
	if d.privateKey != "" {
		signer, err := d.signer()
		if err != nil {
			return nil, err
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if d.password != "" {
		methods = append(methods, ssh.Password(d.password))
	}
	config := &ssh.ClientConfig{
		User:            d.username,
		Auth:            methods,
		Timeout:         d.timeout,
		HostKeyCallback: d.hostKeyCallback(),
	}
	dialer := &net.Dialer{Timeout: d.timeout}
	network, err := dialer.DialContext(ctx, "tcp", d.address)
	if err != nil {
		return nil, err
	}
	connection, channels, requests, err := ssh.NewClientConn(network, d.address, config)
	if err != nil {
		network.Close()
		return nil, err
	}
	return ssh.NewClient(connection, channels, requests), nil
}

func (d *SFTPDriver) signer() (ssh.Signer, error) {
	raw := []byte(d.privateKey)
	if d.passphrase != "" {
		signer, err := ssh.ParsePrivateKeyWithPassphrase(raw, []byte(d.passphrase))
		if err != nil {
			return nil, errorf("sftp private_key: %w", err)
		}
		return signer, nil
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, errorf("sftp private_key: %w", err)
	}
	return signer, nil
}

func (d *SFTPDriver) hostKeyCallback() ssh.HostKeyCallback {
	if d.fingerprint == "" {
		// The frozen mount settings treat an unset fingerprint as trust-on-first-use.
		return ssh.InsecureIgnoreHostKey()
	}
	expected := strings.TrimSpace(d.fingerprint)
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if !strings.EqualFold(fingerprintSHA256(key), expected) {
			return errorf("sftp host key fingerprint mismatch: got %s", fingerprintSHA256(key))
		}
		return nil
	}
}

func fingerprintSHA256(key ssh.PublicKey) string {
	sum := sha256.Sum256(key.Marshal())
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

func (d *SFTPDriver) drop() {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if d.client != nil {
		d.client.Close()
		d.client = nil
	}
	if d.conn != nil {
		d.conn.Close()
		d.conn = nil
	}
}

// Close releases the cached connection.
func (d *SFTPDriver) Close() error {
	d.drop()
	return nil
}

// List returns one directory.
func (d *SFTPDriver) List(ctx context.Context, value string, details bool) ([]Entry, error) {
	target, err := d.path(value)
	if err != nil {
		return nil, err
	}
	client, err := d.clientFor(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := client.ReadDir(target)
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
			entry.Fingerprint = FileFingerprint("sftp", modified.Unix())
		}
		out = append(out, entry)
	}
	return out, nil
}

// Mkdir creates the directory chain.
func (d *SFTPDriver) Mkdir(ctx context.Context, value string) error {
	target, err := d.path(value)
	if err != nil {
		return err
	}
	client, err := d.clientFor(ctx)
	if err != nil {
		return err
	}
	if err := client.MkdirAll(target); err != nil {
		d.drop()
		return mapRemoteError(err, value)
	}
	return nil
}

// Delete removes a file or a whole directory tree.
func (d *SFTPDriver) Delete(ctx context.Context, value string) error {
	target, err := d.path(value)
	if err != nil {
		return err
	}
	client, err := d.clientFor(ctx)
	if err != nil {
		return err
	}
	info, err := client.Lstat(target)
	if err != nil {
		return mapRemoteError(err, value)
	}
	if info.IsDir() {
		err = client.RemoveAll(target)
	} else {
		err = client.Remove(target)
	}
	if err != nil {
		d.drop()
		return mapRemoteError(err, value)
	}
	return CheckCancel(ctx)
}

// Download streams one file.
func (d *SFTPDriver) Download(ctx context.Context, value string, target io.Writer, progress Progress) error {
	source, err := d.path(value)
	if err != nil {
		return err
	}
	client, err := d.clientFor(ctx)
	if err != nil {
		return err
	}
	handle, err := client.Open(source)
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
		return errors.New("sftp file changed during download")
	}
	return nil
}

// ReadRange returns length bytes at offset.
func (d *SFTPDriver) ReadRange(ctx context.Context, value string, offset, length int64) ([]byte, error) {
	if err := CheckCancel(ctx); err != nil {
		return nil, err
	}
	target, err := d.path(value)
	if err != nil {
		return nil, err
	}
	client, err := d.clientFor(ctx)
	if err != nil {
		return nil, err
	}
	handle, err := client.Open(target)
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
		return nil, errors.New("sftp source file changed during range read")
	}
	return buffer, CheckCancel(ctx)
}

// Upload publishes a complete file: a staging name is renamed into place only
// after the whole source was accepted.
func (d *SFTPDriver) Upload(ctx context.Context, value string, source io.Reader, size *int64, progress Progress) (bool, error) {
	target, err := d.path(value)
	if err != nil {
		return false, err
	}
	client, err := d.clientFor(ctx)
	if err != nil {
		return false, err
	}
	if err := client.MkdirAll(path.Dir(target)); err != nil {
		d.drop()
		return false, mapRemoteError(err, value)
	}
	temporary := path.Join(path.Dir(target), TempName(""))
	handle, err := client.Create(temporary)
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
	if closeErr := handle.Close(); closeErr != nil {
		failed = true
	}
	if failed || (size != nil && written != *size) {
		client.Remove(temporary)
		if err := CheckCancel(ctx); err != nil {
			return false, err
		}
		return false, errors.New("source stream ended before the expected file size")
	}
	if err := client.PosixRename(temporary, target); err != nil {
		if err := client.Rename(temporary, target); err != nil {
			client.Remove(temporary)
			return false, mapRemoteError(err, value)
		}
	}
	return false, nil
}

// FileMetadata describes one file.
func (d *SFTPDriver) FileMetadata(ctx context.Context, value string) (Entry, error) {
	target, err := d.path(value)
	if err != nil {
		return Entry{}, err
	}
	client, err := d.clientFor(ctx)
	if err != nil {
		return Entry{}, err
	}
	info, err := client.Stat(target)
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
		Fingerprint: FileFingerprint("sftp", modified.Unix()),
	}, nil
}

// EntryKind probes one component.
func (d *SFTPDriver) EntryKind(ctx context.Context, value string) (Kind, error) {
	normalized, err := NormalizePath(value, false)
	if err != nil {
		return KindMissing, err
	}
	target, err := d.path(normalized)
	if err != nil {
		return KindMissing, err
	}
	client, err := d.clientFor(ctx)
	if err != nil {
		return KindMissing, err
	}
	info, err := client.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return KindMissing, nil
		}
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "no such file") || strings.Contains(message, "not found") {
			return KindMissing, nil
		}
		return KindMissing, mapRemoteError(err, value)
	}
	if info.IsDir() {
		return KindDir, nil
	}
	return KindFile, nil
}

func mapRemoteError(err error, value string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return errorf("%w: %s", fs.ErrNotExist, value)
	}
	if errors.Is(err, context.Canceled) {
		return ErrCancelled
	}
	return err
}
