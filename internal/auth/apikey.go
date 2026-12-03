package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"regexp"
	"strings"
)

// API key scopes from service/system/apiKey.py.
const (
	// ScopeGeneral is api_key (prefix "t-", historical unprefixed keys allowed).
	ScopeGeneral = "general"
	// ScopeExecute is execution_api_key (prefix "tx-").
	ScopeExecute = "execute"
)

var (
	generalKeyPattern   = regexp.MustCompile("^(?:t-)?[0-9a-f]{64}$")
	executionKeyPattern = regexp.MustCompile("^tx-[0-9a-f]{64}$")
)

// APIKeyTable maps a scope to its table; unknown scopes are rejected the same
// way apiKey._table() rejects them.
func APIKeyTable(scope string) (string, bool) {
	switch scope {
	case ScopeGeneral:
		return "api_key", true
	case ScopeExecute:
		return "execution_api_key", true
	}
	return "", false
}

// NormalizeScope returns the effective scope for an absent value ("general").
func NormalizeScope(scope string) string {
	switch scope {
	case "":
		return ScopeGeneral
	case "exec": // Compatibility with earlier React clients.
		return ScopeExecute
	}
	return scope
}

// KeyDigest is apiKey._digest.
func KeyDigest(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// ValidateKeyShape reports whether key has the frozen shape for its scope.
func ValidateKeyShape(scope, key string) bool {
	if scope == ScopeExecute {
		return executionKeyPattern.MatchString(key)
	}
	return generalKeyPattern.MatchString(key)
}

// KeysEqual compares a presented key digest against the stored digest in
// constant time (apiKey.resolveUser uses hmac.compare_digest).
func KeysEqual(presentedDigest, storedDigest string) bool {
	return subtle.ConstantTimeCompare([]byte(presentedDigest), []byte(storedDigest)) == 1
}

// GenerateAPIKey returns a fresh key for the scope, matching apiKey.change:
// "t-" + 64 hex for general and "tx-" + 64 hex for execute.
func GenerateAPIKey(scope string, randHex func(int) (string, error)) (string, error) {
	body, err := randHex(32)
	if err != nil {
		return "", err
	}
	if scope == ScopeExecute {
		return "tx-" + strings.ToLower(body), nil
	}
	return "t-" + strings.ToLower(body), nil
}
