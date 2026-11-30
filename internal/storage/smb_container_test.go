package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startSambaContainer runs a real Samba server through Docker so the SMB driver
// is exercised against the SMB2 wire protocol. The share lives on a named volume
// (no host bind mount, so the test is portable), and the assertions inspect it
// through docker exec. It skips with a clear reason when Docker or the image is
// unavailable, and only runs when TAOSYNC_SMB_CONTAINER=1 requests it.
func startSambaContainer(t *testing.T) (string, int, string) {
	t.Helper()
	if os.Getenv("TAOSYNC_SMB_CONTAINER") != "1" {
		t.Skip("set TAOSYNC_SMB_CONTAINER=1 to run the Samba container test")
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("docker is not available")
	}
	if err := exec.Command(docker, "image", "inspect", "dperson/samba:latest").Run(); err != nil {
		t.Skip("the dperson/samba image is not present")
	}
	name := fmt.Sprintf("taosync-w4-smb-%d", time.Now().UnixNano())
	volume := name + "-share"
	run := exec.Command(docker, "run", "-d", "--rm", "--name", name,
		"-p", "127.0.0.1::445",
		"-v", volume+":/share",
		"dperson/samba:latest",
		"-u", "taosync;secret",
		"-s", "docs;/share;yes;no;no;taosync",
		"-p")
	if output, err := run.CombinedOutput(); err != nil {
		t.Skipf("cannot start the Samba container: %v (%s)", err, strings.TrimSpace(string(output)))
	}
	t.Cleanup(func() {
		_ = exec.Command(docker, "rm", "-f", name).Run()
		_ = exec.Command(docker, "volume", "rm", "-f", volume).Run()
	})

	deadline := time.Now().Add(90 * time.Second)
	lastLine, lastPortErr, lastDialErr := "", "", ""
	for time.Now().Before(deadline) {
		output, err := exec.Command(docker, "port", name, "445/tcp").Output()
		if err != nil {
			lastPortErr = err.Error()
		}
		if err == nil {
			line := strings.TrimSpace(string(output))
			if line != "" {
				firstLine := strings.Split(line, "\n")[0]
				lastLine = firstLine
				if _, portText, splitErr := net.SplitHostPort(firstLine); splitErr == nil {
					if port, convErr := strconv.Atoi(portText); convErr == nil {
						if connection, dialErr := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", portText), 2*time.Second); dialErr == nil {
							connection.Close()
							return "127.0.0.1", port, name
						} else {
							lastDialErr = dialErr.Error()
						}
					}
				}
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	state, _ := exec.Command(docker, "ps", "-a", "--filter", "name="+name, "--format", "{{.Status}}").CombinedOutput()
	ports, _ := exec.Command(docker, "port", name).CombinedOutput()
	logs, _ := exec.Command(docker, "logs", name).CombinedOutput()
	// Containers can be healthy while the host cannot reach a published port
	// (Docker Desktop port publishing is unavailable in some sandboxes). Report
	// both so the reason is unambiguous.
	t.Skipf("the Samba container did not expose a reachable port 445 (status=%q ports=%q line=%q portErr=%q dialErr=%q logs=%q)",
		strings.TrimSpace(string(state)), strings.TrimSpace(string(ports)), lastLine, lastPortErr, lastDialErr, tailLines(string(logs), 6))
	return "", 0, ""
}

func tailLines(value string, count int) string {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	return strings.Join(lines, " | ")
}

func dockerExec(t *testing.T, container string, args ...string) (string, error) {
	t.Helper()
	command := append([]string{"exec", container}, args...)
	output, err := exec.Command("docker", command...).CombinedOutput()
	return string(output), err
}

func readShared(t *testing.T, container, path string) []byte {
	t.Helper()
	output, err := dockerExec(t, container, "cat", "/share/"+strings.TrimPrefix(path, "/"))
	if err != nil {
		t.Fatalf("read %s: %v (%s)", path, err, strings.TrimSpace(output))
	}
	return []byte(output)
}

func sharedExists(t *testing.T, container, path string) bool {
	t.Helper()
	_, err := dockerExec(t, container, "test", "-e", "/share/"+strings.TrimPrefix(path, "/"))
	return err == nil
}

func TestSMBRealServerLifecycle(t *testing.T) {
	host, port, container := startSambaContainer(t)
	driver, err := NewSMBDriver(Config{
		"host": host, "port": port, "share": "docs", "username": "taosync", "password": "secret",
		"root_path": "/", "timeout": 30,
	})
	if err != nil {
		t.Fatalf("smb driver: %v", err)
	}
	defer driver.Close()
	ctx := context.Background()

	payload := bytes.Repeat([]byte("samba-payload-"), 25000)
	size := int64(len(payload))
	if _, err := driver.Upload(ctx, "/in/dir/file.bin", bytes.NewReader(payload), &size, nil); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if stored := readShared(t, container, "in/dir/file.bin"); !bytes.Equal(stored, payload) {
		t.Fatalf("stored bytes differ: %d vs %d", len(stored), len(payload))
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
	rangeData, err := driver.ReadRange(ctx, "/in/dir/file.bin", 64, 32)
	if err != nil || !bytes.Equal(rangeData, payload[64:96]) {
		t.Fatalf("read range: %v", err)
	}
	if kind, err := driver.EntryKind(ctx, "/in/dir/file.bin"); err != nil || kind != KindFile {
		t.Fatalf("entry kind = %v, %v", kind, err)
	}
	if err := Rename(ctx, driver, "/in/dir/file.bin", "renamed.bin", nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if !sharedExists(t, container, "in/dir/renamed.bin") {
		t.Fatal("renamed file missing on the server")
	}
	if err := Move(ctx, driver, "/in/dir/renamed.bin", driver, "/out/moved.bin", &size, nil); err != nil {
		t.Fatalf("move: %v", err)
	}
	if !sharedExists(t, container, "out/moved.bin") {
		t.Fatal("moved file missing on the server")
	}
	if err := driver.Delete(ctx, "/in"); err != nil {
		t.Fatalf("delete tree: %v", err)
	}
	if sharedExists(t, container, "in") {
		t.Fatal("directory survived delete")
	}
	if err := driver.Delete(ctx, "/out/absent.bin"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing delete error = %v", err)
	}
	if _, err := driver.FileMetadata(ctx, "/out"); !errors.Is(err, ErrIsDir) {
		t.Fatalf("directory metadata error = %v", err)
	}
}

func TestSMBRealServerRejectsBadCredentials(t *testing.T) {
	host, port, _ := startSambaContainer(t)
	bad, err := NewSMBDriver(Config{
		"host": host, "port": port, "share": "docs", "username": "taosync", "password": "wrong",
		"root_path": "/", "timeout": 15,
	})
	if err != nil {
		t.Fatalf("smb driver: %v", err)
	}
	defer bad.Close()
	if _, err := bad.List(context.Background(), "/", false); err == nil {
		t.Fatal("wrong password must fail")
	}
}
