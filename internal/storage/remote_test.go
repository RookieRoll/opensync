package storage

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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

// --- Aliyun stand-in: an isolated HTTP service, never a real instance ---

type aliyunItemState struct {
	ID      string
	Name    string
	Type    string
	Parent  string
	Size    int64
	Content string
	Updated string
}

type aliyunStandIn struct {
	mutex   sync.Mutex
	items   map[string]*aliyunItemState
	pending map[string][]byte
	calls   []string
	server  *httptest.Server
}

func newAliyunStandIn(t *testing.T) *aliyunStandIn {
	t.Helper()
	standIn := &aliyunStandIn{
		items:   map[string]*aliyunItemState{"root": {ID: "root", Name: "root", Type: "folder"}},
		pending: map[string][]byte{},
	}
	standIn.server = httptest.NewServer(http.HandlerFunc(standIn.handle))
	t.Cleanup(standIn.server.Close)
	return standIn
}

func (s *aliyunStandIn) record(path string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.calls = append(s.calls, path)
}

func (s *aliyunStandIn) writeJSON(writer http.ResponseWriter, status int, payload any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(payload)
}

func (s *aliyunStandIn) handle(writer http.ResponseWriter, request *http.Request) {
	s.record(request.URL.Path)
	if strings.HasPrefix(request.URL.Path, "/upload/") {
		body, _ := io.ReadAll(request.Body)
		s.mutex.Lock()
		s.pending[strings.TrimPrefix(request.URL.Path, "/upload/")] = body
		s.mutex.Unlock()
		writer.WriteHeader(200)
		return
	}
	if strings.HasPrefix(request.URL.Path, "/download/") {
		id := strings.TrimPrefix(request.URL.Path, "/download/")
		s.mutex.Lock()
		item := s.items[id]
		s.mutex.Unlock()
		if item == nil {
			writer.WriteHeader(404)
			return
		}
		if header := request.Header.Get("Range"); header != "" {
			var start, end int64 = 0, item.Size - 1
			if _, err := fmt.Sscanf(header, "bytes=%d-%d", &start, &end); err == nil {
				if end >= item.Size {
					end = item.Size - 1
				}
				writer.WriteHeader(206)
				writer.Write(s.pendingBytes(item.ID)[start : end+1])
				return
			}
		}
		writer.Write(s.pendingBytes(item.ID))
		return
	}
	if request.Header.Get("Authorization") != "Bearer good-token" {
		s.writeJSON(writer, 401, map[string]any{"code": "AccessTokenExpired", "message": "expired"})
		return
	}
	body := map[string]any{}
	raw, _ := io.ReadAll(request.Body)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	switch request.URL.Path {
	case "/adrive/v1.0/user/getDriveInfo":
		s.writeJSON(writer, 200, map[string]any{"resource_drive_id": "drive-1", "default_drive_id": "drive-1"})
	case "/adrive/v1.0/openFile/list":
		parent := stringOf(body["parent_file_id"])
		s.mutex.Lock()
		items := []map[string]any{}
		for _, item := range s.items {
			if item.Parent == parent && item.ID != "root" {
				items = append(items, map[string]any{
					"file_id": item.ID, "name": item.Name, "type": item.Type,
					"size": item.Size, "updated_at": item.Updated, "content_hash_name": "sha1",
					"content_hash": strings.Repeat("a", 40),
				})
			}
		}
		s.mutex.Unlock()
		s.writeJSON(writer, 200, map[string]any{"items": items, "next_marker": ""})
	case "/adrive/v1.0/openFile/get":
		id := stringOf(body["file_id"])
		s.mutex.Lock()
		item := s.items[id]
		s.mutex.Unlock()
		if item == nil {
			s.writeJSON(writer, 404, map[string]any{"code": "NotFound", "message": "missing"})
			return
		}
		s.writeJSON(writer, 200, map[string]any{"file_id": item.ID, "name": item.Name, "type": item.Type, "size": item.Size})
	case "/adrive/v1.0/openFile/create":
		name := stringOf(body["name"])
		kind := stringOf(body["type"])
		parent := stringOf(body["parent_file_id"])
		id := "id-" + strconv.Itoa(len(s.items)+1)
		item := &aliyunItemState{ID: id, Name: name, Type: kind, Parent: parent, Updated: "2024-05-01T00:00:00Z"}
		if kind != "folder" {
			item.Size = int64(numberOf(body["size"]))
		}
		s.mutex.Lock()
		s.items[id] = item
		s.mutex.Unlock()
		response := map[string]any{"file_id": id, "rapid_upload": false}
		if kind != "folder" {
			uploadID := "upload-" + id
			response["upload_id"] = uploadID
			response["part_info_list"] = []map[string]any{{"part_number": 1, "upload_url": s.server.URL + "/upload/" + uploadID}}
		}
		s.writeJSON(writer, 200, response)
	case "/adrive/v1.0/openFile/getDownloadUrl":
		id := stringOf(body["file_id"])
		s.writeJSON(writer, 200, map[string]any{"url": s.server.URL + "/download/" + id})
	case "/adrive/v1.0/openFile/complete":
		id := stringOf(body["file_id"])
		uploadID := stringOf(body["upload_id"])
		s.mutex.Lock()
		data := s.pending[uploadID]
		if item := s.items[id]; item != nil {
			item.Size = int64(len(data))
			s.pending[id] = data
		}
		s.mutex.Unlock()
		s.writeJSON(writer, 200, map[string]any{"file_id": id})
	case "/adrive/v1.0/openFile/recyclebin/trash":
		id := stringOf(body["file_id"])
		s.mutex.Lock()
		s.removeSubtree(id)
		s.mutex.Unlock()
		s.writeJSON(writer, 200, map[string]any{})
	case "/adrive/v1.0/openFile/update":
		id := stringOf(body["file_id"])
		name := stringOf(body["name"])
		s.mutex.Lock()
		if item := s.items[id]; item != nil {
			item.Name = name
		}
		s.mutex.Unlock()
		s.writeJSON(writer, 200, map[string]any{})
	case "/adrive/v1.0/openFile/move":
		id := stringOf(body["file_id"])
		parent := stringOf(body["to_parent_file_id"])
		s.mutex.Lock()
		if item := s.items[id]; item != nil {
			item.Parent = parent
			// A cloud move carries the target name in the same request.
			if name := stringOf(body["new_name"]); name != "" {
				item.Name = name
			}
		}
		s.mutex.Unlock()
		s.writeJSON(writer, 200, map[string]any{})
	default:
		s.writeJSON(writer, 404, map[string]any{"code": "NotFound", "message": "unknown endpoint " + request.URL.Path})
	}
}

func (s *aliyunStandIn) pendingBytes(id string) []byte {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.pending[id]
}

func (s *aliyunStandIn) removeSubtree(id string) {
	children := []string{}
	for key, item := range s.items {
		if item.Parent == id {
			children = append(children, key)
		}
	}
	for _, child := range children {
		s.removeSubtree(child)
	}
	delete(s.items, id)
	delete(s.pending, id)
}

func stringOf(value any) string {
	text, _ := value.(string)
	return text
}

func numberOf(value any) float64 {
	number, _ := value.(float64)
	return number
}

func TestAliyunRealHTTPLifecycle(t *testing.T) {
	standIn := newAliyunStandIn(t)
	driver, err := NewAliyunDriver(Config{
		"api_url": standIn.server.URL, "access_token": "good-token",
		"root_folder_id": "root", "drive_type": "resource",
	}, nil)
	if err != nil {
		t.Fatalf("aliyun driver: %v", err)
	}
	driver.SetHTTPClient(standIn.server.Client())
	ctx := context.Background()

	if err := driver.Mkdir(ctx, "/docs/sub"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	entries, err := driver.List(ctx, "/docs", false)
	if err != nil || len(entries) != 1 || entries[0].Name != "sub" || !entries[0].IsDir {
		t.Fatalf("list = %+v, %v", entries, err)
	}
	payload := bytes.Repeat([]byte("aliyun-payload-"), 30000)
	size := int64(len(payload))
	if _, err := driver.Upload(ctx, "/docs/file.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	var downloaded bytes.Buffer
	if err := driver.Download(ctx, "/docs/file.bin", &downloaded, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(downloaded.Bytes(), payload) {
		t.Fatalf("download mismatch: %d vs %d bytes", downloaded.Len(), len(payload))
	}
	rangeData, err := driver.ReadRange(ctx, "/docs/file.bin", 10, 40)
	if err != nil || !bytes.Equal(rangeData, payload[10:50]) {
		t.Fatalf("read range: %v", err)
	}
	metadata, err := driver.FileMetadata(ctx, "/docs/file.bin")
	if err != nil || metadata.SizeOrZero() != size || metadata.Fingerprint == "" || metadata.SHA1 == "" {
		t.Fatalf("metadata = %+v, %v", metadata, err)
	}
	if err := driver.Rename(ctx, "/docs/file.bin", "renamed.bin"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := driver.Move(ctx, "/docs/renamed.bin", "/docs/sub/moved.bin", &size, nil); err != nil {
		t.Fatalf("move: %v", err)
	}
	if kind, err := driver.EntryKind(ctx, "/docs/sub/moved.bin"); err != nil || kind != KindFile {
		t.Fatalf("entry kind = %v, %v", kind, err)
	}
	if err := driver.Delete(ctx, "/docs/sub"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if kind, err := driver.EntryKind(ctx, "/docs/sub"); err != nil || kind != KindMissing {
		t.Fatalf("deleted kind = %v, %v", kind, err)
	}
	if _, err := driver.FileMetadata(ctx, "/docs/sub"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing metadata error = %v", err)
	}
	if err := driver.Delete(ctx, "/docs/absent.bin"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing delete error = %v", err)
	}
	if _, err := NewAliyunDriver(Config{}, nil); err == nil {
		t.Fatal("aliyun without a token must fail")
	}
}

func TestAliyunRefreshesExpiredToken(t *testing.T) {
	standIn := newAliyunStandIn(t)
	driver, err := NewAliyunDriver(Config{
		"api_url": standIn.server.URL, "access_token": "stale-token",
		"refresh_token": "refresh-1", "client_id": "id", "root_folder_id": "root",
	}, nil)
	if err != nil {
		t.Fatalf("aliyun driver: %v", err)
	}
	driver.SetHTTPClient(standIn.server.Client())
	refreshes := 0
	driver.SetRefresher(func(ctx context.Context, clientID, secret, refreshToken string) (AliyunSession, error) {
		refreshes++
		if refreshToken != "refresh-1" {
			return AliyunSession{}, errors.New("unexpected refresh token")
		}
		return AliyunSession{AccessToken: "good-token", RefreshToken: "refresh-2"}, nil
	})
	if _, err := driver.List(context.Background(), "/", false); err != nil {
		t.Fatalf("list after refresh: %v", err)
	}
	if refreshes != 1 {
		t.Fatalf("refresh count = %d, want 1", refreshes)
	}
	if _, err := driver.List(context.Background(), "/", false); err != nil {
		t.Fatalf("list with the new token: %v", err)
	}
	if refreshes != 1 {
		t.Fatalf("a cached token must not refresh again (count %d)", refreshes)
	}
}
