package sync

import (
	"os"
	"strings"
	"testing"
)

// TestExcludeMatchesGit parses the golden table in testdata/exclude-golden.txt,
// which was generated with "git check-ignore --no-index" over a materialized
// tree. The frozen jobClient uses PathSpec(GitWildMatchPattern), which is git's
// own rule set, so git is the oracle for this port.
func TestExcludeMatchesGit(t *testing.T) {
	raw, err := os.ReadFile("testdata/exclude-golden.txt")
	if err != nil {
		t.Fatalf("golden table: %v", err)
	}
	matchers := map[string]*Exclude{}
	checked := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimRight(line, "\r")
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			t.Fatalf("bad golden line %q", line)
		}
		set, path, want := fields[0], fields[1], fields[2] == "1"
		matcher, ok := matchers[set]
		if !ok {
			matcher = NewExclude(strings.Split(set, "|"))
			matchers[set] = matcher
		}
		if got := matcher.MatchFile(path); got != want {
			t.Errorf("exclude %q on %q = %v, git says %v", set, path, got, want)
		}
		checked++
	}
	if checked < 200 {
		t.Fatalf("golden table only had %d rows", checked)
	}
}

// TestExcludeParsing covers the persisted ':'-joined column and the operators
// the table cannot express on its own.
func TestExcludeParsing(t *testing.T) {
	if !ParseExclude("").Empty() {
		t.Fatal("empty column must produce no patterns")
	}
	matcher := ParseExclude("*.log::#note:build")
	if matcher.Empty() {
		t.Fatal("expected patterns from a colon separated column")
	}
	if !matcher.MatchFile("a/b/keep.log") || !matcher.MatchFile("build/x") {
		t.Fatal("colon separated patterns must all apply")
	}
	if matcher.MatchFile("keep.txt") {
		t.Fatal("unrelated file must not be excluded")
	}
	// A later negation re-includes a path an earlier pattern excluded.
	matcher = NewExclude([]string{"*.log", "!important.log"})
	if !matcher.MatchFile("x/a.log") || matcher.MatchFile("x/important.log") {
		t.Fatal("negation must re-include the later pattern")
	}
	// A trailing slash makes a pattern directory-only: the name itself is a
	// directory and everything below it is excluded.
	directories := NewExclude([]string{"sub/"})
	if !directories.MatchFile("sub/") || !directories.MatchFile("sub/file.txt") {
		t.Fatal("a directory pattern must cover its subtree")
	}
	if directories.MatchFile("sub") {
		t.Fatal("a directory pattern must not match a plain file of the same name")
	}
	// An invalid class is treated as a literal instead of failing the job.
	if NewExclude([]string{"[abc"}).Empty() {
		t.Fatal("a literal bracket must still compile")
	}
	if !NewExclude([]string{"!"}).Empty() {
		t.Fatal("a lone negation must be ignored")
	}
}
