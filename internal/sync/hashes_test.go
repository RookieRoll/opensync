package sync

import (
	"strings"
	"testing"
)

// TestHashesOnlyTrustWholeFileDigests covers the normalisation rule: only labelled
// digests of the right length are comparable, and a disagreement only counts on a
// shared algorithm.
func TestHashesOnlyTrustWholeFileDigests(t *testing.T) {
	sha1 := strings.Repeat("a", 40)
	valid := normalizeHashes(map[string]string{"SHA-1": sha1, "md5": "zz", "sha256": strings.Repeat("f", 64)})
	if len(valid) != 2 || valid["sha1"] != sha1 || valid["sha256"] == "" {
		t.Fatalf("normalized = %v", valid)
	}
	if hashesDiffer(map[string]string{"sha1": sha1}, map[string]string{"sha1": strings.Repeat("b", 40)}) != true {
		t.Fatal("a shared algorithm with a different digest means different content")
	}
	if hashesDiffer(map[string]string{"md5": strings.Repeat("a", 32)}, map[string]string{"sha1": sha1}) {
		t.Fatal("two different algorithms are not comparable")
	}
	if !compareHashesDiffer(map[string]string{"sha1": sha1}, map[string]string{"sha1": strings.Repeat("b", 40)}, false) == false {
		t.Fatal("an untrusted digest must never decide the copy")
	}
	if !compareHashesDiffer(map[string]string{"sha1": sha1}, map[string]string{"sha1": strings.Repeat("b", 40)}, true) {
		t.Fatal("a trusted digest disagreement must decide the copy")
	}
}
