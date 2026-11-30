package storage

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ftpserver "github.com/fclairamb/ftpserverlib"
	"github.com/spf13/afero"
)

// ftpTestDriver serves one temporary directory over the real FTP protocol, so
// the FTP driver is exercised against a live server instead of a fake client.
type ftpTestDriver struct {
	root     string
	listener net.Listener
	user     string
	password string
}

func (d *ftpTestDriver) GetSettings() (*ftpserver.Settings, error) {
	return &ftpserver.Settings{
		Listener:           d.listener,
		PublicHost:         "127.0.0.1",
		DisableActiveMode:  true,
		DefaultTransferType: ftpserver.TransferTypeBinary,
		Banner:             "taosync test server",
		IdleTimeout:        30,
	}, nil
}

func (d *ftpTestDriver) ClientConnected(cc ftpserver.ClientContext) (string, error) {
	return "taosync test server", nil
}

func (d *ftpTestDriver) ClientDisconnected(cc ftpserver.ClientContext) {}

func (d *ftpTestDriver) AuthUser(cc ftpserver.ClientContext, user, pass string) (ftpserver.ClientDriver, error) {
	if user != d.user || pass != d.password {
		return nil, errors.New("invalid credentials")
	}
	cc.SetPath("/")
	return afero.NewBasePathFs(afero.NewOsFs(), d.root), nil
}

func (d *ftpTestDriver) GetTLSConfig() (*tls.Config, error) { return nil, nil }

func startFTPServer(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	driver := &ftpTestDriver{root: root, listener: listener, user: "taosync", password: "secret"}
	server := ftpserver.NewFtpServer(driver)
	if err := server.Listen(); err != nil {
		listener.Close()
		t.Fatalf("ftp listen: %v", err)
	}
	go func() { _ = server.Serve() }()
	t.Cleanup(func() {
		_ = server.Stop()
		listener.Close()
	})
	return server.Addr(), root
}

func newFTPDriverFor(t *testing.T, address, password string) *FTPDriver {
	t.Helper()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatalf("split address: %v", err)
	}
	portNumber, _ := strconv.Atoi(port)
	driver, err := NewFTPDriver(Config{
		"host": host, "port": portNumber, "username": "taosync", "password": password,
		"root_path": "/", "timeout": 30,
	})
	if err != nil {
		t.Fatalf("ftp driver: %v", err)
	}
	return driver
}

func TestFTPRealProtocolLifecycle(t *testing.T) {
	address, root := startFTPServer(t)
	driver := newFTPDriverFor(t, address, "secret")
	ctx := context.Background()

	payload := bytes.Repeat([]byte("ftp-payload-"), 30000)
	size := int64(len(payload))
	if _, err := driver.Upload(ctx, "/in/dir/file.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	stored, err := os.ReadFile(filepath.Join(root, "in", "dir", "file.bin"))
	if err != nil || !bytes.Equal(stored, payload) {
		t.Fatalf("stored bytes differ: %v", err)
	}
	var downloaded bytes.Buffer
	if err := driver.Download(ctx, "/in/dir/file.bin", &downloaded, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(downloaded.Bytes(), payload) {
		t.Fatalf("download mismatch: %d vs %d bytes", downloaded.Len(), len(payload))
	}
	metadata, err := driver.FileMetadata(ctx, "/in/dir/file.bin")
	if err != nil || metadata.SizeOrZero() != size || metadata.Fingerprint == "" {
		t.Fatalf("metadata = %+v, %v", metadata, err)
	}
	entries, err := driver.List(ctx, "/in/dir", true)
	if err != nil || len(entries) != 1 || entries[0].Name != "file.bin" || entries[0].IsDir {
		t.Fatalf("list = %+v, %v", entries, err)
	}
	if kind, err := driver.EntryKind(ctx, "/in/dir/file.bin"); err != nil || kind != KindFile {
		t.Fatalf("entry kind = %v, %v", kind, err)
	}
	if kind, err := driver.EntryKind(ctx, "/in/dir"); err != nil || kind != KindDir {
		t.Fatalf("directory kind = %v, %v", kind, err)
	}
	if kind, err := driver.EntryKind(ctx, "/in/absent.bin"); err != nil || kind != KindMissing {
		t.Fatalf("missing kind = %v, %v", kind, err)
	}

	if err := Rename(ctx, driver, "/in/dir/file.bin", "renamed.bin", nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "in", "dir", "renamed.bin")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
	if err := Move(ctx, driver, "/in/dir/renamed.bin", driver, "/out/moved.bin", &size, nil); err != nil {
		t.Fatalf("move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "out", "moved.bin")); err != nil {
		t.Fatalf("moved file missing: %v", err)
	}
	if err := driver.Delete(ctx, "/in"); err != nil {
		t.Fatalf("delete tree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "in")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("directory survived delete: %v", err)
	}
	if err := driver.Delete(ctx, "/out/absent.bin"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing delete error = %v", err)
	}
	if _, err := driver.FileMetadata(ctx, "/out"); !errors.Is(err, ErrIsDir) {
		t.Fatalf("directory metadata error = %v", err)
	}
}

func TestFTPRejectsBadCredentialsAndEscapes(t *testing.T) {
	address, root := startFTPServer(t)
	ctx := context.Background()

	bad := newFTPDriverFor(t, address, "wrong")
	if _, err := bad.List(ctx, "/", false); err == nil {
		t.Fatal("wrong password must fail")
	}

	driver := newFTPDriverFor(t, address, "secret")
	if _, err := driver.List(ctx, "/../../etc", false); !errors.Is(err, ErrPathDenied) {
		t.Fatalf("traversal error = %v", err)
	}
	size := int64(4)
	if _, err := driver.Upload(ctx, "/../escape.txt", strings.NewReader("nope"), &size, nil); err == nil {
		t.Fatal("upload outside the root must fail")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("escape wrote outside the mount: %v", err)
	}
}

func TestFTPListsManyEntries(t *testing.T) {
	address, root := startFTPServer(t)
	driver := newFTPDriverFor(t, address, "secret")
	ctx := context.Background()
	folder := filepath.Join(root, "many")
	if err := os.MkdirAll(folder, 0o777); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 260; index++ {
		name := "file-" + strconv.Itoa(1000+index) + ".txt"
		if err := os.WriteFile(filepath.Join(folder, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := driver.List(ctx, "/many", false)
	if err != nil || len(entries) != 260 {
		t.Fatalf("list returned %d entries, %v", len(entries), err)
	}
	names := map[string]bool{}
	for _, entry := range entries {
		names[entry.Name] = true
	}
	for index := 0; index < 260; index++ {
		if !names["file-"+strconv.Itoa(1000+index)+".txt"] {
			t.Fatalf("missing entry %d", index)
		}
	}
}

func TestFTPCancellation(t *testing.T) {
	address, root := startFTPServer(t)
	driver := newFTPDriverFor(t, address, "secret")
	payload := bytes.Repeat([]byte("z"), 2*1024*1024)
	seeded := filepath.Join(root, "seeded.bin")
	if err := os.WriteFile(seeded, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := driver.Download(cancelled, "/seeded.bin", &bytes.Buffer{}, nil); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled download error = %v", err)
	}
	size := int64(len(payload))
	if _, err := driver.Upload(cancelled, "/cancelled.bin", bytes.NewReader(payload), &size, nil); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled upload error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "cancelled.bin")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unexpected cancelled upload state: %v", err)
	}
	// A server-side stall is not simulated: FTP cannot be interrupted mid-flight,
	// so the driver checks the context around every chunk and drops the
	// connection on error.
	_ = time.Second
}
