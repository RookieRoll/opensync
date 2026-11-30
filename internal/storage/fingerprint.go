package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

var digestLengths = map[string]int{"md5": 32, "sha1": 40, "sha256": 64, "sha512": 128}

var hexPattern = regexp.MustCompile("^[0-9a-fA-F]+$")

// FileFingerprint builds an opaque, deterministic version marker from backend
// metadata. The JSON payload and "<namespace>:sha256:<hex>" shape match the
// frozen Python helper so saved source snapshots stay comparable.
func FileFingerprint(namespace string, components ...any) string {
	meaningful := false
	for _, component := range components {
		switch typed := component.(type) {
		case nil:
		case string:
			meaningful = meaningful || typed != ""
		default:
			meaningful = true
		}
	}
	if !meaningful {
		return ""
	}
	parts := make([]string, 0, len(components)+1)
	parts = append(parts, quoteJSON(namespace))
	for _, component := range components {
		parts = append(parts, jsonScalar(component))
	}
	payload := "[" + strings.Join(parts, ",") + "]"
	sum := sha256.Sum256([]byte(payload))
	return namespace + ":sha256:" + hex.EncodeToString(sum[:])
}

// ContentHashes keeps only explicitly labelled backend whole-file digests;
// opaque version markers are not digests.
func ContentHashes(hashes map[string]string) map[string]string {
	valid := make(map[string]string, len(hashes))
	for key, value := range hashes {
		algorithm := strings.ToLower(strings.ReplaceAll(key, "-", ""))
		length, known := digestLengths[algorithm]
		if !known || len(value) != length || !hexPattern.MatchString(value) {
			continue
		}
		valid[algorithm] = strings.ToLower(value)
	}
	return valid
}

// ContentHashesDiffer reports whether any shared digest differs.
func ContentHashesDiffer(source, target map[string]string) bool {
	for algorithm, value := range source {
		if other, ok := target[algorithm]; ok && other != value {
			return true
		}
	}
	return false
}

func jsonScalar(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return quoteJSON(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	default:
		return quoteJSON(strings.TrimSpace(string(mustJSON(typed))))
	}
}

func mustJSON(value any) []byte {
	raw, err := json.Marshal(value)
	if err != nil {
		return []byte("null")
	}
	return raw
}

// quoteJSON encodes one string the way Python's json.dumps(ensure_ascii=True)
// does for the characters version markers can contain.
func quoteJSON(value string) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return `""`
	}
	return strings.TrimRight(buffer.String(), "\n")
}
