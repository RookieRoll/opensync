package jobs

import (
	"encoding/json"
	"fmt"

	"opensync/internal/repository"
	"opensync/internal/settings"
)

// Retry reasons are stored as a JSON array of a locale key plus its parameters
// (common/fileRetryReason.py storedReason). Only reasons this application raises
// itself are stored that way, so rendering them is always safe: user and engine
// diagnostics stay verbatim in errMsg.

// StoredReason splits an error into the persisted (errMsg, retryReason) pair.
func StoredReason(err any) (*string, *string) {
	typed, ok := err.(*ValidationError)
	if !ok {
		if err == nil {
			return nil, nil
		}
		var text string
		switch v := err.(type) {
		case string:
			text = v
		case error:
			text = v.Error()
		case *string:
			if v == nil {
				return nil, nil
			}
			text = *v
		default:
			text = fmt.Sprint(err)
		}
		if text == "" {
			return nil, nil
		}
		return &text, nil
	}
	payload, marshalErr := json.Marshal([]any{typed.Key})
	if marshalErr != nil {
		return nil, nil
	}
	reason := string(payload)
	return nil, &reason
}

// RenderReason replaces a stored reason with its translated text, exactly like
// common/fileRetryReason.renderReason. It mutates the row so callers can return it
// directly.
func RenderReason(row map[string]any, languages ...string) map[string]any {
	lang := settings.DefaultLang
	if len(languages) > 0 && languages[0] != "" {
		lang = languages[0]
	}
	reason, ok := row["retryReason"]
	delete(row, "retryReason")
	if !ok || reason == nil {
		return row
	}
	text, ok := reason.(string)
	if !ok || text == "" {
		return row
	}
	var params []any
	if err := json.Unmarshal([]byte(text), &params); err != nil || len(params) == 0 {
		return row
	}
	key, ok := params[0].(string)
	if !ok {
		return row
	}
	arguments := params[1:]
	row["errMsg"] = settings.DefaultCatalogue().FormatPositional(lang, key, arguments...)
	return row
}

// formatKey translates one locale key with no parameters.
func formatKey(key string) string {
	return settings.DefaultCatalogue().Text(settings.DefaultLang, key)
}

// asInt64 narrows a SQLite/JSON numeric value.
func asInt64(value any) int64 {
	switch v := value.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case bool:
		if v {
			return 1
		}
		return 0
	}
	return 0
}

// asNumeric keeps an integer-ish value as an int64 so the repository can page with
// it; anything else is passed through unchanged.
func asNumeric(value any) (int64, bool) {
	switch v := value.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		if v == float64(int64(v)) {
			return int64(v), true
		}
	}
	return 0, false
}

// asJobID reads a job id from a JSON payload.
func asJobID(value any) (int64, bool) {
	id, ok := asNumeric(value)
	if !ok || id <= 0 {
		return 0, false
	}
	return id, true
}

// strictInt compares only numeric values, mirroring a Python "value == 2" test:
// a numeric string is not the number.
func strictInt(value any) int64 {
	if number, ok := asNumeric(value); ok {
		return number
	}
	return 0
}

// asInt is the loose numeric coercion used for stored job columns.
func asInt(value any) int64 {
	if number, ok := asNumeric(value); ok {
		return number
	}
	text, ok := value.(string)
	if !ok {
		return 0
	}
	var out int64
	for _, ch := range text {
		if ch < '0' || ch > '9' {
			return 0
		}
		out = out*10 + int64(ch-'0')
	}
	return out
}

// MaxSQLiteInteger is untyped and does not fit a 32-bit int, so the guard that
// keeps this import honest names the type explicitly.
var _ int64 = repository.MaxSQLiteInteger
