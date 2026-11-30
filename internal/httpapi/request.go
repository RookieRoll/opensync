package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// maxBodyBytes bounds a JSON API request; the frozen version relied on Tornado's
// default body limit.
const maxBodyBytes = 16 << 20

// Request is the parsed per-request payload: query or form arguments if present,
// otherwise the JSON body (commonService.get_post_data).
type Request struct {
	values map[string]any
	query  url.Values
}

// Argument is one payload value coerced on demand.
type Argument struct {
	raw   any
	ok    bool
	empty bool
}

// ParseRequest builds the payload map used by every handler.
func ParseRequest(r *http.Request) (*Request, error) {
	req := &Request{query: r.URL.Query(), values: map[string]any{}}
	if err := r.ParseForm(); err == nil && len(r.Form) > 0 {
		for key, list := range r.Form {
			// Tornado's request.arguments keeps only the first value.
			req.values[key] = list[0]
		}
	}
	if len(req.values) > 0 && r.Method != http.MethodGet && r.Method != http.MethodDelete {
		return req, nil
	}
	if r.Body == nil {
		return req, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBodyBytes {
		return nil, errors.New("request body too large")
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return req, nil
	}
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		// A raw non-JSON body is what Tornado's callers never produced; treat it as
		// a single unnamed value to keep behaviour obvious rather than silent.
		return nil, fmt.Errorf("unsupported request body")
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	for key, value := range payload {
		req.values[key] = value
	}
	return req, nil
}

// Has reports whether the payload carries key (including null values, matching
// Python's "key in req").
func (r *Request) Has(key string) bool {
	_, ok := r.values[key]
	return ok
}

// Map returns the whole payload, the way a frozen handler received its request
// dict (the "__user"/"__lang" injections included).
func (r *Request) Map() map[string]any {
	out := make(map[string]any, len(r.values))
	for key, value := range r.values {
		out[key] = value
	}
	return out
}

// Keys returns the payload key set.
func (r *Request) Keys() []string {
	keys := make([]string, 0, len(r.values))
	for key := range r.values {
		keys = append(keys, key)
	}
	return keys
}

// Raw returns the untyped value.
func (r *Request) Raw(key string) (any, bool) {
	value, ok := r.values[key]
	return value, ok
}

// Get returns one argument handle.
func (r *Request) Get(key string) Argument {
	value, ok := r.values[key]
	return Argument{raw: value, ok: ok, empty: !ok || value == nil}
}

// QueryValue returns a query-string value (used where the frozen code reads
// request.query).
func (r *Request) QueryValue(key string) string { return r.query.Get(key) }

// HasQuery reports whether the request carried any query string.
func (r *Request) HasQuery() bool { return len(r.query) > 0 }

// Set stores a value after parsing (handler-injected fields such as __user).
func (r *Request) Set(key string, value any) { r.values[key] = value }

// Present reports whether the key exists and is non-null.
func (a Argument) Present() bool { return a.ok && a.raw != nil }

// Missing reports whether the key is absent or null.
func (a Argument) Missing() bool { return !a.Present() }

// String returns the value as text, the way Python str()/dict access behaves for
// JSON numbers and strings.
func (a Argument) String() string {
	switch v := a.raw.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		if v {
			return "True"
		}
		return "False"
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

// Str returns the value as text plus whether it was present.
func (a Argument) Str() (string, bool) {
	if a.Missing() {
		return "", false
	}
	return a.String(), true
}

// RequiredString returns the value or an error naming the field.
func (a Argument) RequiredString(field string) (string, error) {
	value, ok := a.Str()
	if !ok {
		return "", BusinessMissing(field)
	}
	return value, nil
}

// Int converts the value to int64, accepting JSON numbers and numeric strings.
func (a Argument) Int() (int64, error) {
	if a.Missing() {
		return 0, BusinessMissing("value")
	}
	switch v := a.raw.(type) {
	case float64:
		return int64(v), nil
	case bool:
		if v {
			return 1, nil
		}
		return 0, nil
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return 0, &BusinessError{Key: "lost_part"}
		}
		return parsed, nil
	case json.Number:
		return v.Int64()
	}
	return 0, &BusinessError{Key: "lost_part"}
}

// IntOr returns the int value or the fallback when the key is absent.
func (a Argument) IntOr(fallback int64) (int64, error) {
	if a.Missing() {
		return fallback, nil
	}
	return a.Int()
}

// Bool interprets the value the way the frozen boolean checks do: real JSON
// booleans, plus the strings '1'/'true'.
func (a Argument) Bool() bool {
	switch v := a.raw.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true":
			return true
		}
	}
	return false
}

// Object returns the value as a JSON object.
func (a Argument) Object() (map[string]any, error) {
	object, ok := a.raw.(map[string]any)
	if !ok {
		return nil, &BusinessError{Key: "lost_part"}
	}
	return object, nil
}

// List returns the value as a JSON array.
func (a Argument) List() ([]any, error) {
	list, ok := a.raw.([]any)
	if !ok {
		return nil, &BusinessError{Key: "lost_part"}
	}
	return list, nil
}

// BusinessMissing is the frozen G('lost_part') error for a missing field.
func BusinessMissing(field string) error {
	return &BusinessError{Key: "lost_part"}
}
