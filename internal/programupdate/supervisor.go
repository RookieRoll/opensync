package programupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const RestartExitCode = 75

func slotName(digest string) (string, error) {
	b, err := hex.DecodeString(digest)
	if err != nil || len(b) != sha256.Size || strings.ToLower(digest) != digest {
		return "", fail("update_not_trusted")
	}
	if runtime.GOOS == "windows" {
		return digest + ".exe", nil
	}
	return digest + ".bin", nil
}

func writeMarker(path string, value any) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".marker-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(value)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

type receipt struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}
type installation struct {
	Base   [2]int64 `json:"base"`
	Active string   `json:"active"`
	Result *receipt `json:"result,omitempty"`
}

func readMarker(path string, value any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, value)
}

// Supervise keeps the original executable as the rollback target. Each candidate
// must match its digest and signal HTTP readiness before it becomes active.
func Supervise(ctx context.Context, base string, args []string) error {
	info, err := os.Stat(base)
	if err != nil {
		return err
	}
	directory := filepath.Join(filepath.Dir(base), "."+filepath.Base(base)+"-updates")
	channel, err := os.MkdirTemp("", "taosync-launch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(channel)
	stateFile := filepath.Join(directory, "active.json")
	stamp := [2]int64{info.Size(), info.ModTime().UnixNano()}
	var state installation
	if readMarker(stateFile, &state) != nil || state.Base != stamp {
		state = installation{Base: stamp}
	}
	if state.Result != nil {
		if err := writeMarker(filepath.Join(channel, "result"), state.Result); err != nil {
			return err
		}
	}
	candidate, attempt := state.Active, ""
	for ctx.Err() == nil {
		readyAtStart := candidate == ""
		target := base
		if candidate != "" {
			var name string
			name, err = slotName(candidate)
			if err == nil {
				target = filepath.Join(directory, name)
				err = checkSlot(target, candidate)
			}
		} else {
			err = nil
		}
		if err == nil {
			_ = os.Remove(filepath.Join(channel, "ready"))
			err = runWorker(ctx, target, args, directory, channel, candidate != "", func() error {
				readyAtStart = true
				if attempt == "" {
					return nil
				}
				next := installation{Base: stamp, Active: candidate, Result: &receipt{ID: attempt, Status: "started"}}
				if err := writeMarker(stateFile, next); err != nil {
					return err
				}
				if err := writeMarker(filepath.Join(channel, "result"), next.Result); err != nil {
					return err
				}
				state = next
				attempt = ""
				return nil
			})
		}
		if ctx.Err() != nil || err == nil {
			return nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == RestartExitCode {
			var request struct{ ID, Digest string }
			requestPath := filepath.Join(channel, "request")
			if err = readMarker(requestPath, &request); err != nil {
				return err
			}
			if _, err = slotName(request.Digest); err != nil {
				return err
			}
			if err = os.Remove(requestPath); err != nil {
				return err
			}
			attempt, candidate = request.ID, request.Digest
			continue
		}
		if readyAtStart {
			return err
		}
		if candidate == state.Active {
			state.Active = ""
		}
		if attempt == "" && state.Result != nil {
			attempt = state.Result.ID
		}
		state.Result = &receipt{ID: attempt, Status: "rollback"}
		if err = writeMarker(stateFile, state); err != nil {
			return err
		}
		if err = writeMarker(filepath.Join(channel, "result"), state.Result); err != nil {
			return err
		}
		attempt, candidate = "", state.Active
	}
	return nil
}

func checkSlot(path, digest string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return fail("update_not_trusted")
	}
	return nil
}

func runWorker(ctx context.Context, target string, args []string, directory, channel string, verifyReady bool, ready func() error) error {
	command := exec.Command(target, append([]string{"--taosync-worker"}, args...)...)
	command.Env = append(os.Environ(), "TAO_UPDATE_DIR="+directory, "TAO_UPDATE_CHANNEL="+channel, "TAOSYNC_PARENT_PIPE=1")
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	input, err := command.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	if err := command.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	stop := func() {
		input.Close()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = command.Process.Kill()
			<-done
		}
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	deadline := time.Now().Add(120 * time.Second)
	for {
		select {
		case err := <-done:
			if verifyReady && err == nil {
				return fmt.Errorf("candidate exited before readiness")
			}
			return err
		case <-ctx.Done():
			stop()
			return nil
		case <-tick.C:
			if !verifyReady {
				tick.Stop()
				continue
			}
			if _, err := os.Stat(filepath.Join(channel, "ready")); err == nil {
				if err = ready(); err != nil {
					stop()
					return err
				}
				verifyReady = false
				tick.Stop()
			} else if time.Now().After(deadline) {
				stop()
				return errors.New("candidate readiness timed out")
			}
		}
	}
}
