package sync

import (
	"regexp"
	"strings"
)

// Whole-file hash keys the frozen fileFingerprint.contentHashes accepts, with
// their required hex length.
var hashLengths = map[string]int{"md5": 32, "sha1": 40, "sha256": 64, "sha512": 128}

var hexOnly = regexp.MustCompile("^[0-9a-fA-F]+$")

// normalizeHashes keeps only explicitly labelled whole-file digests. Opaque
// version markers (fingerprints) are not digests and never reach a comparison.
func normalizeHashes(raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	valid := make(map[string]string, len(raw))
	for key, value := range raw {
		algorithm := strings.ReplaceAll(strings.ToLower(key), "-", "")
		length, known := hashLengths[algorithm]
		if !known || len(value) != length || !hexOnly.MatchString(value) {
			continue
		}
		valid[algorithm] = strings.ToLower(value)
	}
	if len(valid) == 0 {
		return nil
	}
	return valid
}

// hashesDiffer reports a same-algorithm disagreement, the frozen
// contentHashesDiffer rule. Callers must decide whether the hashes may be
// trusted first; see compareHashesDiffer.
func hashesDiffer(source, target map[string]string) bool {
	for algorithm, sourceHash := range normalizeHashes(source) {
		if targetHash, ok := normalizeHashes(target)[algorithm]; ok && targetHash != sourceHash {
			return true
		}
	}
	return false
}

// compareHashesDiffer is the copy decision rule.
//
// trusted is true only when both listings came from the built-in engine, whose
// backends compute the digest over the whole file. An external OpenList
// instance reports whatever its own backend produced; those values are kept for
// source change detection (see sourceEntryChanged) but are never evidence that
// two files with the same size are the same content. When no trusted hash is
// available the comparison degrades to the size check the caller already did.
func compareHashesDiffer(source, target map[string]string, trusted bool) bool {
	if !trusted {
		return false
	}
	return hashesDiffer(source, target)
}

// hashesKnown reports whether any usable whole-file digest exists.
func hashesKnown(raw map[string]string) bool { return len(normalizeHashes(raw)) > 0 }
