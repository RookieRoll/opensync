package scheduler

import (
	"testing"

	"opensync/internal/jobs"
)

// TestSameValueRules pins the numeric-vs-text comparison rule.
func TestSameValueRules(t *testing.T) {
	// Two different non-numeric strings must differ (this was the defect: both
	// collapsed to 0 through the numeric coercion).
	if jobs.SameValue("/a", "/b") {
		t.Fatal("two different paths compared equal")
	}
	if !jobs.SameValue("/a", "/a") {
		t.Fatal("identical paths compared different")
	}
	// Numbers compare numerically across JSON and Go shapes.
	if !jobs.SameValue(int64(5), float64(5)) {
		t.Fatal("int64 5 and float64 5 differed")
	}
	if jobs.SameValue(int64(5), int64(6)) {
		t.Fatal("5 and 6 compared equal")
	}
	// nil is only equal to nil.
	if jobs.SameValue(nil, "") || jobs.SameValue("", nil) {
		t.Fatal("nil compared equal to an empty string")
	}
	if !jobs.SameValue(nil, nil) {
		t.Fatal("nil differed from nil")
	}
	// A numeric string and the same number are the same column value: a client may
	// send minFileSize as "5" while the stored row holds int64 5, and that must not be
	// treated as a source change.
	if !jobs.SameValue("5", int64(5)) {
		t.Fatal("the string \"5\" differed from the number 5")
	}
	// A numeric string and a different number do differ.
	if jobs.SameValue("6", int64(5)) {
		t.Fatal("the string \"6\" compared equal to the number 5")
	}
}
