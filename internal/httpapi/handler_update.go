package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"taosync/internal/programupdate"
)

// updateInfo is controller/updateController.UpdateInfo -> programUpdate.info.
func (s *Server) updateInfo(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	return s.update.Info(), nil
}

// updateCheck is UpdateCheck: the current/latest comparison a browser polls.
func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	return s.update.Check(r.Context()), nil
}

// updateReleases is UpdateReleases: the release catalog, or HTTP 503 with code
// 503 when no trust origin could be reached.
func (s *Server) updateReleases(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	catalog, err := s.update.Releases(r.Context())
	if err != nil {
		WriteJSON(w, http.StatusServiceUnavailable,
			Result{Code: http.StatusServiceUnavailable, Msg: s.errorText(ctx, err)})
		return nil, handled
	}
	return catalog, nil
}

// onlineUpdate is OnlineUpdate: start or inspect the running download (GET) and
// cancel it (DELETE). Android install triggers are retired with Android support.
func (s *Server) onlineUpdate(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		if s.update.OnlineSnapshot()["phase"] == "idle" {
			catalog, err := s.update.Releases(r.Context())
			if err != nil {
				return nil, err
			}
			versionChoice, _ := ctx.Request.Get("version").Str()
			sourceChoice, _ := ctx.Request.Get("source").Str()
			if _, err := s.update.StartOnline(catalog, versionChoice, sourceChoice); err != nil {
				return nil, err
			}
		}
		return withMessage(s.update.OnlineSnapshot(), s.update.MessageKey(), ctx), nil
	case http.MethodDelete:
		snapshot := s.update.CancelOnline()
		return withMessage(snapshot, "", ctx), nil
	}
	return nil, NotImplemented(ctx, "update online "+r.Method)
}

// onlineUpdatePackage is OnlineUpdatePackage. It serves a staged Android APK,
// which v0.2 no longer produces, so the frozen "unsupported" answer is returned.
func (s *Server) onlineUpdatePackage(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	WriteJSON(w, http.StatusConflict, Result{Code: http.StatusConflict, Msg: ctx.Text("update_unsupported")})
	return nil, handled
}

// programUpload is ProgramUpload: a manual desktop package upload.
func (s *Server) programUpload(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	if r.Method != http.MethodPost {
		return nil, statusError(w, http.StatusMethodNotAllowed, ctx.Text("update_method"))
	}
	if r.Header.Get("X-TaoSync-Update") != "1" ||
		!strings.HasPrefix(r.Header.Get("Content-Type"), "application/octet-stream") {
		return nil, statusError(w, http.StatusForbidden, ctx.Text("update_headers"))
	}
	if !s.update.Supported() {
		return nil, statusError(w, http.StatusConflict, ctx.Text("update_unsupported"))
	}
	length, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("Content-Length")), 10, 64)
	if err != nil || length <= 0 || length > MaxUploadBytes {
		return nil, statusError(w, http.StatusRequestEntityTooLarge, ctx.Text("update_size"))
	}
	staged, err := os.CreateTemp(s.update.UpdateDir(), "upload-")
	if err != nil {
		return nil, statusError(w, http.StatusInsufficientStorage, ctx.Text("update_stage_failed"))
	}
	stagedPath := staged.Name()
	defer os.Remove(stagedPath)
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(staged, hash), io.LimitReader(r.Body, MaxUploadBytes+1))
	closeErr := staged.Close()
	if err != nil || closeErr != nil || written > MaxUploadBytes {
		return nil, statusError(w, http.StatusInsufficientStorage, ctx.Text("update_write_failed"))
	}
	rawDigest := hex.EncodeToString(hash.Sum(nil))
	digest, err := programupdate.PreparePayload(stagedPath, rawDigest, MaxUploadBytes)
	if err != nil {
		return nil, err
	}
	if err := s.update.VerifyDigest(r.Context(), digest, nil); err != nil {
		return nil, err
	}
	attempt := digest[:32]
	if err := s.update.InstallVerified(stagedPath, digest, attempt); err != nil {
		return nil, err
	}
	return map[string]any{"id": attempt}, nil
}

// withMessage adds the localized status message to an online snapshot.
func withMessage(snapshot map[string]any, key string, ctx *Context) map[string]any {
	if key != "" {
		snapshot["message"] = ctx.Text(key)
	}
	return snapshot
}

// handled marks a response the handler already wrote.
var handled = error(handledError{})

type handledError struct{}

func (handledError) Error() string { return "response already written" }

// statusError reports one business failure with an explicit HTTP status.
func statusError(w http.ResponseWriter, status int, message string) error {
	WriteJSON(w, status, Result{Code: status, Msg: message})
	return handled
}

// MaxUploadBytes is programUpdate.MAX_BYTES.
const MaxUploadBytes = programupdate.MaxBytes
