package programupdate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// OnlineState is the frozen updateController._initial_online_state payload.
type OnlineState struct {
	ID               any    `json:"id"`
	Phase            string `json:"phase"`
	Mode             any    `json:"mode"`
	RequestedVersion any    `json:"requestedVersion"`
	Version          any    `json:"version"`
	Channel          any    `json:"channel"`
	RequestedSource  any    `json:"requestedSource"`
	Source           any    `json:"source"`
	LatencyMs        any    `json:"latencyMs"`
	DownloadedBytes  int64  `json:"downloadedBytes"`
	TotalBytes       any    `json:"totalBytes"`
	InstallStatus    any    `json:"installStatus"`
	InstallDetail    any    `json:"installDetail"`
	PackageReady     bool   `json:"packageReady"`
	PackageFilename  any    `json:"packageFilename"`
	ErrorKey         string `json:"-"`
}

func (s OnlineState) snapshot() map[string]any {
	return map[string]any{
		"id":               s.ID,
		"phase":            s.Phase,
		"mode":             s.Mode,
		"requestedVersion": s.RequestedVersion,
		"version":          s.Version,
		"channel":          s.Channel,
		"requestedSource":  s.RequestedSource,
		"source":           s.Source,
		"latencyMs":        s.LatencyMs,
		"downloadedBytes":  s.DownloadedBytes,
		"totalBytes":       s.TotalBytes,
		"installStatus":    s.InstallStatus,
		"installDetail":    s.InstallDetail,
		"packageReady":     s.PackageReady,
		"packageFilename":  s.PackageFilename,
		"message":          "",
	}
}

// idleState is a fresh state machine.
func idleState() OnlineState { return OnlineState{Phase: "idle"} }

// OnlineSnapshot reports the current attempt.
func (s *Service) OnlineSnapshot() map[string]any {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.state == nil {
		return idleState().snapshot()
	}
	return s.state.snapshot()
}

// StartOnline resolves the selection and downloads it in the background. The
// returned snapshot is taken right after the attempt is registered.
func (s *Service) StartOnline(catalog map[string]any, versionChoice, sourceChoice string) (map[string]any, error) {
	if !s.Supported() {
		return nil, fail("update_unsupported")
	}
	selected, sources, isAuto, err := Select(catalog, versionChoice, sourceChoice)
	if err != nil {
		return nil, err
	}
	// An automatic source choice with several candidates starts by probing them.
	phase := "downloading"
	var initialSource any = sources[0]
	if isAuto && len(sources) > 1 {
		phase = "probing"
		initialSource = nil
	}
	id, err := randomID()
	if err != nil {
		return nil, &Error{Key: err.Error()}
	}
	s.mutex.Lock()
	if s.attemptCancel != nil {
		s.mutex.Unlock()
		return nil, fail("update_busy")
	}
	state := OnlineState{
		ID:               id,
		Phase:            phase,
		Mode:             map[bool]string{true: "auto", false: "manual"}[isAuto],
		RequestedVersion: versionChoice,
		Version:          selected["version"],
		Channel:          selected["channel"],
		RequestedSource:  sourceChoice,
		Source:           initialSource,
		PackageFilename:  selected["filename"],
	}
	s.state = &state
	ctx, cancel := context.WithCancel(context.Background())
	s.attemptCancel = cancel
	snapshot := state.snapshot()
	s.mutex.Unlock()

	go s.runOnline(ctx, id, selected, sources)
	return snapshot, nil
}

// CancelOnline stops the running attempt, keeping the last snapshot.
func (s *Service) CancelOnline() map[string]any {
	s.mutex.Lock()
	cancel := s.attemptCancel
	idle := idleState()
	s.state = &idle
	snapshot := s.state.snapshot()
	s.mutex.Unlock()
	if cancel != nil {
		cancel()
	}
	return snapshot
}

// runOnline downloads the selected release, verifies it and stages it.
func (s *Service) runOnline(ctx context.Context, id string, selected map[string]any, sources []map[string]any) {
	defer func() {
		s.mutex.Lock()
		s.attemptCancel = nil
		s.mutex.Unlock()
	}()
	directory := s.options.UpdateDir
	if err := os.MkdirAll(directory, 0700); err != nil {
		s.fail(id, "update_stage_failed")
		return
	}
	staged := filepath.Join(directory, "update-"+id)
	if len(sources) > 1 {
		source, latency, err := s.fastestSource(ctx, sources)
		if err != nil {
			s.fail(id, keyOf(err))
			return
		}
		sources = []map[string]any{source}
		s.mutex.Lock()
		if s.state != nil && s.state.ID == id {
			s.state.LatencyMs = latency
		}
		s.mutex.Unlock()
	}
	digest := ""
	var failure string
	for _, source := range sources {
		endpoint := stringOf(source["url"])
		if endpoint == "" {
			continue
		}
		s.setPhase(id, "downloading", nil)
		s.mutex.Lock()
		if s.state != nil && s.state.ID == id {
			s.state.Source = source
		}
		s.mutex.Unlock()
		computed, err := s.download(ctx, endpoint, staged, MaxBytes, func(loaded, total int64) {
			s.setProgress(id, loaded, total)
		})
		if err != nil {
			failure = keyOf(err)
			continue
		}
		digest = computed
		failure = ""
		s.mutex.Lock()
		if s.state != nil && s.state.ID == id {
			s.state.Source = source
		}
		s.mutex.Unlock()
		break
	}
	if failure != "" {
		_ = os.Remove(staged)
		s.fail(id, failure)
		return
	}
	s.setPhase(id, "verifying", nil)
	prepared, err := PreparePayload(staged, digest, MaxBytes)
	if err != nil {
		_ = os.Remove(staged)
		s.fail(id, keyOf(err))
		return
	}
	version := stringOf(selected["version"])
	if err := s.VerifyDigest(ctx, prepared, &version); err != nil {
		_ = os.Remove(staged)
		s.fail(id, keyOf(err))
		return
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.state == nil || s.state.ID != id || ctx.Err() != nil {
		_ = os.Remove(staged)
		return
	}
	if err := s.InstallVerified(staged, prepared, id); err != nil {
		_ = os.Remove(staged)
		s.state.Phase = "failed"
		s.state.ErrorKey = keyOf(err)
		return
	}
	s.state.Phase = "restarting"
	s.state.PackageReady = true
	s.state.InstallStatus = "accepted"
}

func (s *Service) setPhase(id, phase string, err error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.state == nil || s.state.ID != id {
		return
	}
	s.state.Phase = phase
	if err != nil {
		s.state.ErrorKey = keyOf(err)
	}
}

// fastestSource probes the first byte concurrently, cancelling outstanding reads
// once a mirror returns actual package data.
func (s *Service) fastestSource(parent context.Context, sources []map[string]any) (map[string]any, int64, error) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	type result struct {
		source       map[string]any
		milliseconds int64
	}
	responses := make(chan result, len(sources))
	for _, source := range sources {
		go func() {
			start := time.Now()
			available := false
			defer func() {
				var r result
				if available {
					r = result{source, max(int64(1), time.Since(start).Milliseconds())}
				}
				responses <- r
			}()
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, stringOf(source["url"]), nil)
			if err != nil {
				return
			}
			request.Header.Set("Range", "bytes=0-0")
			request.Header.Set("Accept-Encoding", "identity")
			response, err := s.client().Do(request)
			if err != nil {
				return
			}
			defer response.Body.Close()
			if (response.StatusCode != 200 && response.StatusCode != 206) || response.ContentLength > MaxBytes || strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/html") {
				return
			}
			var b [1]byte
			_, err = io.ReadFull(response.Body, b[:])
			available = err == nil
		}()
	}
	for range sources {
		select {
		case <-ctx.Done():
			return nil, 0, fail("update_source_unreachable")
		case r := <-responses:
			if r.source != nil {
				return r.source, r.milliseconds, nil
			}
		}
	}
	return nil, 0, fail("update_source_unreachable")
}

func (s *Service) setProgress(id string, loaded, total int64) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.state == nil || s.state.ID != id {
		return
	}
	s.state.DownloadedBytes = loaded
	if total > 0 {
		s.state.TotalBytes = total
	}
}

func (s *Service) fail(id, key string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.state == nil || s.state.ID != id {
		return
	}
	s.state.Phase = "failed"
	s.state.ErrorKey = key
}

// keyOf renders any error as the locale key the client understands.
func keyOf(err error) string {
	var keyed interface{ LocaleKey() string }
	if errors.As(err, &keyed) {
		return keyed.LocaleKey()
	}
	return err.Error()
}

func randomID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// MessageKey reports the locale key of the last failure, for the handler.
func (s *Service) MessageKey() string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.state == nil {
		return ""
	}
	return s.state.ErrorKey
}
