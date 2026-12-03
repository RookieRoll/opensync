package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"

	"opensync/internal/programupdate"
)

// updateInfo is controller/updateController.UpdateInfo -> programUpdate.info.
func (s *Server) updateInfo(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	return s.update.Info(), nil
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
	length := r.ContentLength
	if length <= 0 || length > MaxUploadBytes {
		return nil, statusError(w, http.StatusRequestEntityTooLarge, ctx.Text("update_size"))
	}
	if err := os.MkdirAll(s.update.UpdateDir(), 0700); err != nil {
		return nil, statusError(w, http.StatusInsufficientStorage, ctx.Text("update_stage_failed"))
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
	if err != nil || closeErr != nil || written != length {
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
