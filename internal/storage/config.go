package storage

import (
	"strconv"
	"strings"
)

// Config is one mount's stored settings. Values keep the JSON shapes the frozen
// Python mapper produced (strings, numbers, booleans, null).
type Config map[string]any

// String returns the first non-empty string value for keys.
func (c Config) String(keys ...string) string {
	for _, key := range keys {
		if value, ok := c[key]; ok && value != nil {
			if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
				return text
			}
		}
	}
	return ""
}

// Int returns the first numeric value for keys, or the fallback.
func (c Config) Int(fallback int, keys ...string) int {
	for _, key := range keys {
		value, ok := c[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case int:
			return typed
		case int64:
			return int(typed)
		case float64:
			return int(typed)
		case string:
			if parsed, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil {
				return parsed
			}
		}
	}
	return fallback
}

// Int64 returns the first numeric value for keys, or the fallback.
func (c Config) Int64(fallback int64, keys ...string) int64 {
	for _, key := range keys {
		value, ok := c[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case int:
			return int64(typed)
		case int64:
			return typed
		case float64:
			return int64(typed)
		case string:
			if parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil {
				return parsed
			}
		}
	}
	return fallback
}

// PositiveInt returns the first positive numeric value for keys, or the
// fallback. The frozen settings use "value or default", where 0 means unset.
func (c Config) PositiveInt(fallback int, keys ...string) int {
	if value := c.Int(0, keys...); value > 0 {
		return value
	}
	return fallback
}

// Bool reports a truthy setting (booleans and 1/0, as stored by the frozen app).
func (c Config) Bool(keys ...string) bool {
	for _, key := range keys {
		value, ok := c[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case bool:
			return typed
		case int:
			return typed != 0
		case int64:
			return typed != 0
		case float64:
			return typed != 0
		case string:
			switch strings.ToLower(strings.TrimSpace(typed)) {
			case "1", "true", "yes", "on":
				return true
			}
		}
	}
	return false
}

// Has reports whether a setting is present and not null.
func (c Config) Has(key string) bool {
	value, ok := c[key]
	return ok && value != nil
}
