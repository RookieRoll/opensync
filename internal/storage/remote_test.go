package storage

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// --- SFTP stand-in: a real SSH server with the sftp subsystem on loopback ---

func startSFTPServer(t *testing.T) (string, ssh.PublicKey) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	config := &ssh.ServerConfig{
		PasswordCallback: func(metadata ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if metadata.User() == "taosync" && string(password) == "secret" {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
	}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go serveSSHConnection(connection, config)
		}
	}()
	return listener.Addr().String(), signer.PublicKey()
}

func serveSSHConnection(connection net.Conn, config *ssh.ServerConfig) {
	_, channels, requests, err := ssh.NewServerConn(connection, config)
	if err != nil {
		connection.Close()
		return
	}
	go ssh.DiscardRequests(requests)
	for newChannel := range channels {
		if newChannel.ChannelType() != "session" {
			newChannel.Reject(ssh.UnknownChannelType, "unknown channel")
			continue
		}
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer channel.Close()
			for request := range channelRequests {
				approved := request.Type == "subsystem" && len(request.Payload) >= 4 && string(request.Payload[4:]) == "sftp"
				if err := request.Reply(approved, nil); err != nil {
					return
				}
				if !approved {
					continue
				}
				server, err := sftp.NewServer(channel)
				if err != nil {
					return
				}
				if err := server.Serve(); err != nil && !errors.Is(err, io.EOF) {
					return
				}
				return
			}
		}()
	}
}

func TestSFTPRealProtocolLifecycle(t *testing.T) {
	address, hostKey := startSFTPServer(t)
	root := t.TempDir()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	portNumber, _ := strconv.Atoi(port)
	sum := sha256.Sum256(hostKey.Marshal())
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])

	driver, err := NewSFTPDriver(Config{
		"host": host, "port": portNumber, "username": "taosync", "password": "secret",
		"root_path": "", "host_key_fingerprint": fingerprint,
	})
	if err != nil {
		t.Fatalf("sftp driver: %v", err)
	}
	// The stand-in server exposes the local filesystem, so the mount root is a
	// temporary directory handed to the driver by path.
	driver.root = filepath.ToSlash(root)
	defer driver.Close()

	ctx := context.Background()
	payload := bytes.Repeat([]byte("sftp-payload-"), 40000)
	size := int64(len(payload))
	if _, err := driver.Upload(ctx, "/in/dir/file.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "in", "dir", "file.bin")); err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("stored bytes differ: %v", err)
	}
	var downloaded bytes.Buffer
	if err := driver.Download(ctx, "/in/dir/file.bin", &downloaded, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(downloaded.Bytes(), payload) {
		t.Fatal("download mismatch")
	}
	metadata, err := driver.FileMetadata(ctx, "/in/dir/file.bin")
	if err != nil || metadata.SizeOrZero() != size || metadata.Fingerprint == "" {
		t.Fatalf("metadata = %+v, %v", metadata, err)
	}
	rangeData, err := driver.ReadRange(ctx, "/in/dir/file.bin", 100, 32)
	if err != nil || !bytes.Equal(rangeData, payload[100:132]) {
		t.Fatalf("read range: %v", err)
	}
	entries, err := driver.List(ctx, "/in/dir", true)
	if err != nil || len(entries) != 1 || entries[0].Name != "file.bin" {
		t.Fatalf("list = %+v, %v", entries, err)
	}
	if err := Rename(ctx, driver, "/in/dir/file.bin", "renamed.bin", nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if kind, err := driver.EntryKind(ctx, "/in/dir/renamed.bin"); err != nil || kind != KindFile {
		t.Fatalf("entry kind = %v, %v", kind, err)
	}
	if err := Move(ctx, driver, "/in/dir/renamed.bin", driver, "/out/moved.bin", &size, nil); err != nil {
		t.Fatalf("move: %v", err)
	}
	if err := driver.Delete(ctx, "/in"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "in")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory survived delete: %v", err)
	}

	badFingerprint, err := NewSFTPDriver(Config{
		"host": host, "port": portNumber, "username": "taosync", "password": "secret",
		"host_key_fingerprint": "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
	})
	if err != nil {
		t.Fatalf("sftp driver: %v", err)
	}
	if _, err := badFingerprint.List(ctx, "/", false); err == nil {
		t.Fatal("a mismatched host key must be refused")
	}
	if _, err := NewSFTPDriver(Config{"host": host, "username": "taosync"}); err == nil {
		t.Fatal("missing credentials must fail")
	}
	if _, err := NewSFTPDriver(Config{"host": host, "username": "taosync", "password": "p", "host_key_fingerprint": "md5:aa"}); err == nil {
		t.Fatal("a non-SHA256 fingerprint must fail")
	}
}
