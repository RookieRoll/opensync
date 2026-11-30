package sync

// Package sync is the Go peer of the frozen service/syncJob/jobClient.py:
// it plans a file-level sync between a source directory and one or more
// target directories, executes the transfers, caches directory listings and
// records the file-level retry items.
//
// Invariants kept from the frozen implementation:
//
//   - A file transfer never runs inside a database write transaction. This
//     package opens no transaction at all: every write goes through the Store
//     port as one short call, before a transfer starts or after it finished.
//   - Comparison is speed-first. A size mismatch is enough to copy. Whole-file
//     hashes are used only when both sides already carry the same algorithm
//     from a trusted backend; a missing hash degrades to the size comparison.
//     Hashes reported by an external OpenList engine feed source change
//     detection only, never the "same file" decision (see hashes.go).
//   - A full sync that meets an empty source must fail and leave the target
//     untouched; target exclusions still protect target-only entries.
//   - Move mode deletes a source file only after every target copy was
//     re-verified and the source metadata was re-read.

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Failure codes owned by the sync layer. They are stable identifiers: the
// caller localizes them and the database stores the code plus its parameters
// as JSON, exactly like the frozen FileRetryError args.
const (
	CodeSourceTargetOverlap      = "source_target_overlap"
	CodeDestinationPathsOverlap  = "destination_paths_overlap"
	CodeSourceEmptyProtect       = "source_empty_protect"
	CodeSourceListingIncomplete  = "source_listing_incomplete"
	CodeMoveDeliveryIncomplete   = "move_delivery_incomplete"
	CodeMoveTargetExists         = "move_target_exists"
	CodeMoveTargetVerifyFailed   = "move_target_verify_failed"
	CodeMoveTargetSizeMismatch   = "move_target_size_mismatch"
	CodeMoveTargetHashMismatch   = "move_target_hash_mismatch"
	CodeSourceChangedDuringMove  = "source_changed_during_move"
	CodeSourceVersionUnavailable = "source_version_unavailable"
	CodeCopySuccessButDeleteFail = "copy_success_but_delete_fail"
	CodeMoveRemoveDirFail        = "move_remove_dir_fail"
	CodeScanError                = "scan_error"
	CodeCopyInterrupted          = "copy_interrupted"
	CodeTaskTimeoutAbort         = "task_timeout_abort"
	CodeFileRetryInvalidName     = "file_retry_invalid_name"
	CodeFileRetryDeleteNotAllow  = "file_retry_delete_not_allowed"
	CodeFileRetrySourceChanged   = "file_retry_source_or_method_changed"
	CodeFileRetryInvalidPath     = "file_retry_invalid_path"
	CodeFileRetryExcluded        = "file_retry_excluded"
	CodeFileRetryWrongDst        = "file_retry_wrong_destination"
	CodeFileRetrySourceMissing   = "file_retry_source_missing_or_size"
	CodeTargetNotWritable        = "target_not_writable"
)

// Error is a typed, application-owned failure. The code is what the UI
// translates; the parameters are substituted into the localized text.
type Error struct {
	Code   string   `json:"code"`
	Params []string `json:"params,omitempty"`
}

// Error implements error; the code alone is the message the logs show.
func (e *Error) Error() string { return e.Code }

// Errorf builds a typed failure.
func Errorf(code string, params ...string) *Error {
	return &Error{Code: code, Params: params}
}

// CodeOf reports the stable code of err, or "" when err is not typed.
func CodeOf(err error) string {
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Code
	}
	return ""
}

// reason splits an error into a display message and the stored form, mirroring
// the frozen storedReason: only typed failures are stored as JSON so the reader
// can translate them later.
func reason(err error) (string, *Error) {
	if err == nil {
		return "", nil
	}
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Error(), typed
	}
	return err.Error(), nil
}

// storeReason serialises a typed failure for the retryReason column.
func storeReason(typed *Error) ([]byte, error) {
	if typed == nil {
		return nil, nil
	}
	return json.Marshal(typed)
}

// loadReason decodes a persisted retryReason value.
func loadReason(raw []byte) *Error {
	if len(raw) == 0 {
		return nil
	}
	typed := &Error{}
	if json.Unmarshal(raw, typed) != nil || typed.Code == "" {
		return nil
	}
	return typed
}

// message formats a typed failure with its parameters for logs and records.
func message(err error) string {
	if err == nil {
		return ""
	}
	var typed *Error
	if errors.As(err, &typed) {
		if len(typed.Params) == 0 {
			return typed.Code
		}
		return fmt.Sprintf("%s(%s)", typed.Code, joinParams(typed.Params))
	}
	return err.Error()
}

func joinParams(params []string) string {
	out := ""
	for index, param := range params {
		if index > 0 {
			out += ", "
		}
		out += param
	}
	return out
}
