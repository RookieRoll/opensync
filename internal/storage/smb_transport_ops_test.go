package storage

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSMBDriverSendsNativeOperations(t *testing.T) {
	transport := newSMBFakeShare()
	driver := newSMBForTest(t, transport)
	ctx := context.Background()

	payload := bytes.Repeat([]byte("smb-payload-"), 5000)
	size := int64(len(payload))
	if _, err := driver.Upload(ctx, "/dir/file.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	ops := transport.operations()
	if ops[0] != "MkdirAll:team/dir" {
		t.Fatalf("upload must create the parent first, ops = %v", ops)
	}
	openFile := ""
	for _, op := range ops {
		if strings.HasPrefix(op, "OpenFile:") {
			openFile = op
		}
	}
	parts := strings.Split(openFile, ":")
	if len(parts) != 3 || !isStagingName(parts[1]) {
		t.Fatalf("upload must write to a staging name, got %q", openFile)
	}
	wantFlags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if parts[2] != fmt.Sprintf("%#x", wantFlags) {
		t.Fatalf("upload flags = %s, want %#x", parts[2], wantFlags)
	}
	stored, ok := transport.content("team/dir/file.bin")
	if !ok || !bytes.Equal(stored, payload) {
		t.Fatalf("published bytes differ (present=%v, %d bytes)", ok, len(stored))
	}
	if closed := ops[len(ops)-2]; closed != "Close:"+parts[1] {
		t.Fatalf("staging handle must close before the rename, ops tail = %v", ops[len(ops)-3:])
	}
	if published := ops[len(ops)-1]; published != "Rename:"+parts[1]+"->team/dir/file.bin" {
		t.Fatalf("publish rename = %q", published)
	}

	var downloaded bytes.Buffer
	if err := driver.Download(ctx, "/dir/file.bin", &downloaded, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(downloaded.Bytes(), payload) {
		t.Fatal("download mismatch")
	}
	if ops := transport.operations(); !containsOp(ops, "Open:team/dir/file.bin") {
		t.Fatalf("download must open the published name, ops = %v", ops)
	}

	rangeData, err := driver.ReadRange(ctx, "/dir/file.bin", 7, 23)
	if err != nil || !bytes.Equal(rangeData, payload[7:30]) {
		t.Fatalf("read range = %v", err)
	}
	if len(transport.readAt) == 0 || transport.readAt[len(transport.readAt)-1] != "team/dir/file.bin@7" {
		t.Fatalf("range read bytes = %v", transport.readAt)
	}

	if err := driver.Rename(ctx, "/dir/file.bin", "renamed.bin"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if ops := transport.operations(); !containsOp(ops, "Rename:team/dir/file.bin->team/dir/renamed.bin") {
		t.Fatalf("native rename missing, ops tail = %v", ops[len(ops)-3:])
	}
	if err := driver.Move(ctx, "/dir/renamed.bin", "/other/moved.bin", &size, nil); err != nil {
		t.Fatalf("move: %v", err)
	}
	ops = transport.operations()
	if !containsOp(ops, "MkdirAll:team/other") || !containsOp(ops, "Rename:team/dir/renamed.bin->team/other/moved.bin") {
		t.Fatalf("native move missing, ops tail = %v", ops[len(ops)-4:])
	}

	entries, err := driver.List(ctx, "/other", true)
	if err != nil || len(entries) != 1 || entries[0].Name != "moved.bin" || !strings.HasPrefix(entries[0].Fingerprint, "smb:sha256:") {
		t.Fatalf("list = %+v, %v", entries, err)
	}
	if kind, err := driver.EntryKind(ctx, "/other/moved.bin"); err != nil || kind != KindFile {
		t.Fatalf("entry kind = %v, %v", kind, err)
	}
	if kind, err := driver.EntryKind(ctx, "/other/absent.bin"); err != nil || kind != KindMissing {
		t.Fatalf("missing kind = %v, %v", kind, err)
	}

	if err := driver.Delete(ctx, "/other"); err != nil {
		t.Fatalf("delete tree: %v", err)
	}
	ops = transport.operations()
	tail := ops[len(ops)-3:]
	if tail[0] != "Lstat:team/other/moved.bin" || tail[1] != "Remove:team/other/moved.bin" || tail[2] != "Remove:team/other" {
		t.Fatalf("recursive delete ops = %v", tail)
	}
	if !containsOp(ops, "ReadDir:team/other") {
		t.Fatalf("recursive delete must list the directory, ops = %v", ops)
	}
	if _, ok := transport.content("team/other/moved.bin"); ok {
		t.Fatal("file survived the recursive delete")
	}
	if err := driver.Delete(ctx, "/other/absent.bin"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing delete error = %v", err)
	}
	if err := driver.Rename(ctx, "/other/moved.bin", "bad/name"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("invalid rename target error = %v", err)
	}
}

func TestSMBDriverPublishesNothingWhenCancelled(t *testing.T) {
	transport := newSMBFakeShare()
	driver := newSMBForTest(t, transport)

	ctx, cancel := context.WithCancel(context.Background())
	reader := &cancellingReader{cancelAfter: 2048, cancel: cancel, payload: bytes.Repeat([]byte("c"), 8192)}
	size := int64(len(reader.payload))
	if _, err := driver.Upload(ctx, "/dir/cancelled.bin", reader, &size, nil); !errors.Is(err, ErrCancelled) {
		t.Fatalf("cancelled upload error = %v", err)
	}
	ops := transport.operations()
	if containsOp(ops, "Rename:team/dir/.taosync-") {
		t.Fatalf("cancelled upload must not publish, ops = %v", ops)
	}
	if !containsOp(ops, "Remove:team/dir/.taosync-") {
		t.Fatalf("cancelled upload must remove its staging file, ops = %v", ops)
	}
	if _, ok := transport.content("team/dir/cancelled.bin"); ok {
		t.Fatal("cancelled upload published a destination")
	}
}

func TestSMBDriverPropagatesTransportErrors(t *testing.T) {
	transport := newSMBFakeShare()
	transport.fail = fmt.Errorf("%w: denied", fs.ErrPermission)
	driver := newSMBForTest(t, transport)
	size := int64(4)
	if _, err := driver.Upload(context.Background(), "/dir/file.bin", strings.NewReader("data"), &size, nil); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("transport error = %v", err)
	}
	if _, err := driver.FileMetadata(context.Background(), "/dir/absent.bin"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing metadata error = %v", err)
	}
}

type cancellingReader struct {
	payload     []byte
	offset      int
	cancelAfter int
	cancel      context.CancelFunc
}

func (r *cancellingReader) Read(p []byte) (int, error) {
	if r.offset >= len(r.payload) {
		return 0, io.EOF
	}
	read := copy(p, r.payload[r.offset:])
	r.offset += read
	if r.offset >= r.cancelAfter {
		r.cancel()
	}
	return read, nil
}

func containsOp(ops []string, prefix string) bool {
	for _, op := range ops {
		if strings.HasPrefix(op, prefix) {
			return true
		}
	}
	return false
}

// TestSMBClientEmitsRealSMB2Frames pins the production transport: go-smb2 must
// send a real SMB2 NEGOTIATE request over TCP before anything else.
func TestSMBClientEmitsRealSMB2Frames(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	frames := make(chan []byte, 1)
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		defer connection.Close()
		_ = connection.SetReadDeadline(time.Now().Add(10 * time.Second))
		// go-smb2 writes a 4-byte NetBIOS transport header before the SMB2 packet.
		frame := make([]byte, 0, 4096)
		buffer := make([]byte, 4096)
		for len(frame) < 4+64 {
			read, err := connection.Read(buffer)
			if read > 0 {
				frame = append(frame, buffer[:read]...)
			}
			if err != nil {
				break
			}
		}
		frames <- frame
	}()

	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	portNumber, _ := strconv.Atoi(port)
	driver, err := NewSMBDriver(Config{
		"host": host, "port": portNumber, "share": "docs", "username": "user", "password": "pass", "timeout": 10,
	})
	if err != nil {
		t.Fatalf("smb driver: %v", err)
	}
	if _, err := driver.List(context.Background(), "/", false); err == nil {
		t.Fatal("dialing a non-SMB listener must fail")
	}
	frame := <-frames
	if len(frame) < 4+64 {
		t.Fatalf("captured frame too short: %d bytes", len(frame))
	}
	// NetBIOS session message header: 0x00 and a 24-bit big-endian length.
	if frame[0] != 0x00 {
		t.Fatalf("transport header = %x, want a session message", frame[0:4])
	}
	length := int(frame[1])<<16 | int(frame[2])<<8 | int(frame[3])
	if length < 64 || length != len(frame)-4 {
		t.Fatalf("declared SMB2 length = %d, captured %d", length, len(frame)-4)
	}
	packet := frame[4:]
	if !bytes.Equal(packet[0:4], []byte{0xFE, 'S', 'M', 'B'}) {
		t.Fatalf("protocol id = %x, want fe534d42", packet[0:4])
	}
	if structureSize := binary.LittleEndian.Uint16(packet[4:6]); structureSize != 64 {
		t.Fatalf("structure size = %d, want 64", structureSize)
	}
	if command := binary.LittleEndian.Uint16(packet[12:14]); command != 0x0000 {
		t.Fatalf("first SMB2 command = %#x, want NEGOTIATE", command)
	}
	if flags := binary.LittleEndian.Uint32(packet[16:20]); flags&0x1 != 0 {
		t.Fatalf("client frame must not set SERVER_TO_REDIR, flags = %#x", flags)
	}
	if messageID := binary.LittleEndian.Uint64(packet[24:32]); messageID != 0 {
		t.Fatalf("first message id = %d, want 0", messageID)
	}
}
