package programupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("TAOSYNC_UPDATE_TEST_WORKER"); mode != "" && len(os.Args) > 1 && os.Args[1] == "--taosync-worker" {
		channel := os.Getenv("TAO_UPDATE_CHANNEL")
		base := os.Getenv("TAOSYNC_UPDATE_TEST_BASE")
		current, _ := os.Executable()
		if samePath(base, current) {
			var previous receipt
			if readMarker(filepath.Join(channel, "result"), &previous) == nil && previous.Status == "rollback" {
				os.Exit(0)
			}
			if err := writeMarker(filepath.Join(channel, "request"), map[string]string{"digest": os.Getenv("TAOSYNC_UPDATE_TEST_DIGEST"), "id": "test"}); err != nil {
				os.Exit(1)
			}
			os.Exit(RestartExitCode)
		}
		if mode == "rollback" {
			os.Exit(3)
		}
		if os.WriteFile(filepath.Join(channel, "ready"), []byte("1"), 0600) != nil {
			os.Exit(1)
		}
		for i := 0; i < 100; i++ {
			var result receipt
			if readMarker(filepath.Join(channel, "result"), &result) == nil && result.Status == "started" {
				os.Exit(0)
			}
			time.Sleep(20 * time.Millisecond)
		}
		os.Exit(2)
	}
	os.Exit(m.Run())
}

func TestSupervisorActivatesOrRollsBackCandidate(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	name, _ := slotName(digest)
	for _, mode := range []string{"started", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			base := filepath.Join(root, "base"+filepath.Ext(self))
			copyExecutable := func(dest string) {
				t.Helper()
				src, e := os.Open(self)
				if e != nil {
					t.Fatal(e)
				}
				defer src.Close()
				dst, e := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
				if e != nil {
					t.Fatal(e)
				}
				_, e = io.Copy(dst, src)
				e = errors.Join(e, dst.Close())
				if e != nil {
					t.Fatal(e)
				}
			}
			copyExecutable(base)
			dir := filepath.Join(root, "."+filepath.Base(base)+"-updates")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			copyExecutable(filepath.Join(dir, name))
			t.Setenv("TAOSYNC_UPDATE_TEST_WORKER", mode)
			t.Setenv("TAOSYNC_UPDATE_TEST_BASE", base)
			t.Setenv("TAOSYNC_UPDATE_TEST_DIGEST", digest)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := Supervise(ctx, base, nil); err != nil {
				t.Fatal(err)
			}
			var state installation
			if err := readMarker(filepath.Join(dir, "active.json"), &state); err != nil {
				t.Fatal(err)
			}
			if state.Result == nil || state.Result.ID != "test" || state.Result.Status != mode || (mode == "started") != (state.Active == digest) {
				t.Fatalf("state = %+v", state)
			}
		})
	}
}
