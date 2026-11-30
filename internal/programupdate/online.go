package programupdate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// OnlineState is the frozen updateController._initial_online_state payload.
type OnlineState struct {
	ID               any     `json:"id"`
	Phase            string  `json:"phase"`
	Mode             any     `json:"mode"`
	RequestedVersion any     `json:"requestedVersion"`
	Version          any     `json:"version"`
	Channel          any     `json:"channel"`
	RequestedSource  any     `json:"requestedSource"`
	Source           any     `json:"source"`
	LatencyMs        any     `json:"latencyMs"`
	DownloadedBytes  int64   `json:"downloadedBytes"`
	TotalBytes       any     `json:"totalBytes"`
	InstallStatus    any     `json:"installStatus"`
	InstallDetail    any     `json:"installDetail"`
	PackageReady     bool    `json:"packageReady"`
	PackageFilename  any     `json:"packageFilename"`
	ErrorKey         string  `json:"-"`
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
		Mode:             "manual",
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
	s.mutex.Unlock()

	go s.runOnline(ctx, id, selected, sources)
	return state.snapshot(), nil
}

// CancelOnline stops the running attempt, keeping the last snapshot.
func (s *Service) CancelOnline() map[string]any {
	s.mutex.Lock()
	cancel := s.attemptCancel
	if s.state != nil {
		s.state.Phase = "idle"
		s.state.ErrorKey = ""
	}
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
	staged := filepath.Join(directory, "update-"+id)
	digest := ""
	var failure string
	for _, source := range sources {
		endpoint := stringOf(source["url"])
		if endpoint == "" {
			continue
		}
		s.setPhase(id, "downloading", nil)
		computed, err := s.Download(ctx, endpoint, staged, MaxBytes, func(fraction float64) {
			s.setProgress(id, fraction)
		})
		if err != nil {
			failure = keyOf(err)
			continue
		}
		digest = computed
		failure = ""
		s.mutex.Lock()
		if s.state != nil {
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
	prepared, err := PreparePayload(staged, digest, MaxBytes)
	if err != nil {
		_ = os.Remove(staged)
		s.fail(id, keyOf(err))
		return
	}
	if err := s.VerifyDigest(ctx, prepared, nil); err != nil {
		_ = os.Remove(staged)
		s.fail(id, keyOf(err))
		return
	}
	if err := s.InstallVerified(staged, prepared, id); err != nil {
		_ = os.Remove(staged)
		s.fail(id, keyOf(err))
		return
	}
	s.mutex.Lock()
	if s.state != nil {
		s.state.Phase = "ready_to_install"
		s.state.PackageReady = true
		s.state.InstallStatus = "accepted"
	}
	s.mutex.Unlock()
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

func (s *Service) setProgress(id string, fraction float64) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.state == nil || s.state.ID != id || s.state.TotalBytes == nil {
		return
	}
	if total, ok := s.state.TotalBytes.(int64); ok && total > 0 {
		s.state.DownloadedBytes = int64(fraction * float64(total))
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
