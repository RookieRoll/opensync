package sync

import (
	"regexp"
	"strings"
)

// Exclude is the job's exclusion list: gitignore-style patterns that keep a
// source or target entry out of the plan. The frozen jobClient builds
// PathSpec.from_lines(GitWildMatchPattern, exclude.split(':')) and asks it about
// paths relative to the compared root, with a trailing '/' on directories, so
// this matcher takes the same input and follows the same git rules.
type Exclude struct {
	patterns []excludePattern
}

type excludePattern struct {
	re     *regexp.Regexp
	negate bool
}

// ParseExclude reads the persisted ':'-joined exclude column.
func ParseExclude(raw string) *Exclude {
	if strings.TrimSpace(raw) == "" {
		return &Exclude{}
	}
	return NewExclude(strings.Split(raw, ":"))
}

// NewExclude compiles patterns. Unparsable patterns are ignored: a broken entry
// must not abort a sync, matching PathSpec.from_lines.
func NewExclude(patterns []string) *Exclude {
	out := &Exclude{patterns: make([]excludePattern, 0, len(patterns))}
	for _, raw := range patterns {
		if compiled, ok := compileExclude(raw); ok {
			out.patterns = append(out.patterns, compiled)
		}
	}
	return out
}

// Empty reports whether no usable pattern exists.
func (e *Exclude) Empty() bool { return e == nil || len(e.patterns) == 0 }

// MatchFile reports whether path is excluded. Later patterns win, so a negation
// can re-include a path an earlier pattern excluded.
func (e *Exclude) MatchFile(path string) bool {
	if e == nil {
		return false
	}
	excluded := false
	for _, pattern := range e.patterns {
		if pattern.re.MatchString(path) {
			excluded = !pattern.negate
		}
	}
	return excluded
}

func compileExclude(raw string) (excludePattern, bool) {
	pattern := strings.TrimRight(raw, " ")
	if pattern == "" || strings.HasPrefix(pattern, "#") {
		return excludePattern{}, false
	}
	out := excludePattern{}
	if strings.HasPrefix(pattern, "!") {
		out.negate = true
		pattern = pattern[1:]
	}
	if pattern == "" {
		return excludePattern{}, false
	}
	if strings.HasPrefix(pattern, "\\") {
		pattern = pattern[1:]
	}
	deep := false
	if strings.HasSuffix(pattern, "/**") {
		// A trailing "/**" matches everything inside, never the directory itself.
		deep = true
		pattern = strings.TrimSuffix(pattern, "/**")
	}
	dirOnly := strings.HasSuffix(pattern, "/")
	pattern = strings.TrimSuffix(pattern, "/")
	if pattern == "" {
		return excludePattern{}, false
	}
	if pattern == "**" {
		out.re = regexp.MustCompile("^.*$")
		return out, true
	}
	anchored := strings.Contains(pattern, "/")
	expression, err := regexp.Compile(anchor(pattern, anchored) + tail(dirOnly, deep))
	if err != nil {
		return excludePattern{}, false
	}
	out.re = expression
	return out, true
}

func anchor(pattern string, anchored bool) string {
	body := gitPattern(pattern)
	if !anchored {
		// A pattern without a separator matches at any depth (git's rule).
		return "^(?:.*/)?" + body
	}
	return "^" + strings.TrimPrefix(body, "/")
}

func tail(dirOnly, deep bool) string {
	if deep {
		return "/.+$"
	}
	if dirOnly {
		// "foo/" is a directory: the directory form and its children match, a
		// plain file called "foo" does not.
		return "(?:/.*)$"
	}
	// A pattern that matches a directory also matches everything below it.
	return "(?:/.*)?$"
}

// gitPattern translates one gitignore pattern into a regexp body. Only the
// operators git defines are special: **, *, ? and [...] classes.
func gitPattern(pattern string) string {
	var out strings.Builder
	literal := strings.Builder{}
	flush := func() {
		if literal.Len() > 0 {
			out.WriteString(regexp.QuoteMeta(literal.String()))
			literal.Reset()
		}
	}
	for index := 0; index < len(pattern); index++ {
		char := pattern[index]
		switch char {
		case '*':
			if index+1 < len(pattern) && pattern[index+1] == '*' {
				index++
				if index+1 < len(pattern) && pattern[index+1] == '/' {
					index++
					flush()
					out.WriteString("(?:.*/)?")
					continue
				}
				flush()
				out.WriteString(".*")
				continue
			}
			flush()
			out.WriteString("[^/]*")
		case '?':
			flush()
			out.WriteString("[^/]")
		case '[':
			end := strings.IndexByte(pattern[index:], ']')
			if end <= 1 {
				literal.WriteByte(char)
				continue
			}
			class := pattern[index : index+end+1]
			flush()
			if strings.HasPrefix(class, "[!") {
				class = "[^" + class[2:]
			}
			class = strings.ReplaceAll(class, "\\", "\\\\")
			out.WriteString(class)
			index += end
		default:
			literal.WriteByte(char)
		}
	}
	flush()
	return out.String()
}
