// Package httpapi implements TaoSync's HTTP contract: the frozen route table, the
// code/data/msg JSON envelope, the two distinct 401 cases, and the static SPA
// handler.
package httpapi

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
)

// Result is the frozen commonService.result_map envelope.
type Result struct {
	Code int    `json:"code"`
	Data any    `json:"data"`
	Msg  string `json:"msg"`
}

// ContentTypeJSON is the content type every API response uses.
const ContentTypeJSON = "application/json; charset=UTF-8"

// BusinessError carries a message key (already-translated text is passed through
// as-is) back to the caller.
type BusinessError struct {
	// Key is a locale key; Text overrides Key when non-empty.
	Key  string
	Text string
}

func (e *BusinessError) Error() string {
	if e.Text != "" {
		return e.Text
	}
	return e.Key
}

// Errorf builds a business error from an already formatted text.
func Errorf(text string) error { return &BusinessError{Text: text} }

// KeyError builds a business error from a locale key.
func KeyError(key string) error { return &BusinessError{Key: key} }

// WriteJSON writes one envelope.
func WriteJSON(w http.ResponseWriter, status int, result Result) {
	body, err := json.Marshal(result)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", ContentTypeJSON)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// WriteData writes a successful envelope.
func WriteData(w http.ResponseWriter, data any) {
	WriteJSON(w, http.StatusOK, Result{Code: http.StatusOK, Data: data})
}

// WriteMessage writes a successful envelope carrying only a message.
func WriteMessage(w http.ResponseWriter, msg string) {
	WriteJSON(w, http.StatusOK, Result{Code: http.StatusOK, Msg: msg})
}

// WriteFailure writes a business failure: HTTP 200 with code 500, as the frozen
// handle_request does.
func WriteFailure(w http.ResponseWriter, msg string) {
	WriteJSON(w, http.StatusOK, Result{Code: http.StatusInternalServerError, Msg: msg})
}

// WriteBusinessStatus writes a non-200 business code with HTTP 200.
func WriteBusinessStatus(w http.ResponseWriter, code int, msg string) {
	WriteJSON(w, http.StatusOK, Result{Code: code, Msg: msg})
}

// WriteHTTPFailure writes an HTTP error status carrying the same envelope; only
// an invalid Authorization header uses this (frozen: status 401 + api_key_invalid).
func WriteHTTPFailure(w http.ResponseWriter, status int, msg string) {
	WriteJSON(w, status, Result{Code: status, Msg: msg})
}

// LogError records an unexpected internal error.
func LogError(logger *log.Logger, action string, err error) {
	if logger != nil && err != nil {
		logger.Printf("%s failed: %v", action, err)
	}
}

// IsBusiness reports whether err is an expected business error.
func IsBusiness(err error) bool {
	var business *BusinessError
	return errors.As(err, &business)
}
