// Package trustmanifest implements the release manifest wire format shared by the
// release tooling and the public API service: version ordering, download source
// catalogs and manifest parse/encode. It deliberately has no HTTP or SQLite
// dependency so scripts can import it directly.
package trustmanifest

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	labelPattern        = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$")
	localeKeyPattern    = regexp.MustCompile("^[A-Za-z0-9_-]{2,32}$")
	stableVersionRegexp = regexp.MustCompile(`^[vV]?[0-9]+(?:\.[0-9]+)*$`)
	versionCoreRegexp   = regexp.MustCompile(`^[vV]?([0-9]+(?:\.[0-9]+)*)(?:-(.+))?$`)
	devBuildRegexp      = regexp.MustCompile("(?i)(?:^|[-_.])build([0-9]+)$")
	trailingDigitsRegex = regexp.MustCompile("([0-9]+)$")
	sha256Regexp        = regexp.MustCompile("^[a-f0-9]{64}$")
	placeholderRegexp   = regexp.MustCompile("\\{([^{}]+)\\}")
	numericPartRegexp   = regexp.MustCompile("[0-9]+")
)

// IsLabel reports whether value is a valid manifest label (version, arch or source id).
func IsLabel(value string) bool { return labelPattern.MatchString(value) }

// IsStableVersion reports whether version is a released version such as v0.5.3.
func IsStableVersion(version string) bool { return stableVersionRegexp.MatchString(version) }

// Version is a parsed TaoSync version: core numbers, stable flag and build number
// (only meaningful for DEV builds, where -1 means "no build number").
type Version struct {
	Core   []int
	Stable bool
	Build  int
}

// ParseVersion parses a version string, reporting false when it is not recognized.
func ParseVersion(version string) (Version, bool) {
	text := strings.TrimSpace(version)
	if text == "" {
		return Version{}, false
	}
	match := versionCoreRegexp.FindStringSubmatch(text)
	if match == nil {
		return Version{}, false
	}
	parts := strings.Split(match[1], ".")
	core := make([]int, len(parts))
	for i, part := range parts {
		number, err := strconv.Atoi(part)
		if err != nil {
			return Version{}, false
		}
		core[i] = number
	}
	suffix := match[2]
	if suffix == "" {
		return Version{Core: core, Stable: true, Build: 0}, true
	}
	if build := devBuildRegexp.FindStringSubmatch(suffix); build != nil {
		number, err := strconv.Atoi(build[1])
		if err != nil {
			return Version{}, false
		}
		return Version{Core: core, Build: number}, true
	}
	// Legacy/test fallback (e.g. v0.5.3-dev1 or v0.3.0-pre.beta1).
	if trailing := trailingDigitsRegex.FindStringSubmatch(suffix); trailing != nil {
		number, err := strconv.Atoi(trailing[1])
		if err != nil {
			return Version{}, false
		}
		return Version{Core: core, Build: number}, true
	}
	return Version{Core: core, Build: -1}, true
}

// CompareVersions orders two versions (-1, 0, 1); ok is false when either is unparseable.
func CompareVersions(left, right string) (int, bool) {
	parsedLeft, okLeft := ParseVersion(left)
	parsedRight, okRight := ParseVersion(right)
	if !okLeft || !okRight {
		return 0, false
	}
	width := max(len(parsedLeft.Core), len(parsedRight.Core))
	if result := compareNumberSlices(parsedLeft.Core, parsedRight.Core, width); result != 0 {
		return result, true
	}
	if parsedLeft.Stable != parsedRight.Stable {
		if parsedLeft.Stable {
			return 1, true
		}
		return -1, true
	}
	if parsedLeft.Stable {
		return 0, true
	}
	switch {
	case parsedLeft.Build > parsedRight.Build:
		return 1, true
	case parsedLeft.Build < parsedRight.Build:
		return -1, true
	}
	return 0, true
}

// IsNewerVersion reports whether candidate is strictly newer than current.
// An empty or unparseable current accepts any parseable candidate.
func IsNewerVersion(candidate, current string) bool {
	if _, ok := ParseVersion(candidate); !ok {
		return false
	}
	if _, ok := ParseVersion(current); !ok {
		return true
	}
	result, ok := CompareVersions(candidate, current)
	return ok && result > 0
}

// StableKey is the numeric sort key of a stable version, compared like a Python tuple.
type StableKey []int

// Compare orders two stable keys the way Python compares the equivalent tuples.
func (k StableKey) Compare(other StableKey) int {
	for i := 0; i < len(k) && i < len(other); i++ {
		switch {
		case k[i] > other[i]:
			return 1
		case k[i] < other[i]:
			return -1
		}
	}
	switch {
	case len(k) > len(other):
		return 1
	case len(k) < len(other):
		return -1
	}
	return 0
}

// StableVersionKey is the numeric sort key of a stable version string.
func StableVersionKey(version string) StableKey {
	text := strings.TrimLeft(version, "v")
	parts := strings.Split(text, ".")
	key := make(StableKey, len(parts))
	for i, part := range parts {
		key[i], _ = strconv.Atoi(part)
	}
	return key
}

// NaturalPart is one segment of a natural sort key.
type NaturalPart struct {
	Numeric bool
	Number  int
	Text    string
}

// NaturalKey sorts mixed text/number version strings the way the release tooling does.
type NaturalKey []NaturalPart

// Compare orders two natural keys; numeric segments sort numerically, text segments
// case-insensitively. Numeric segments order before text segments.
func (k NaturalKey) Compare(other NaturalKey) int {
	for i := 0; i < len(k) && i < len(other); i++ {
		left, right := k[i], other[i]
		if left.Numeric != right.Numeric {
			if left.Numeric {
				return -1
			}
			return 1
		}
		if left.Numeric {
			switch {
			case left.Number > right.Number:
				return 1
			case left.Number < right.Number:
				return -1
			}
			continue
		}
		if result := strings.Compare(left.Text, right.Text); result != 0 {
			return result
		}
	}
	switch {
	case len(k) > len(other):
		return 1
	case len(k) < len(other):
		return -1
	}
	return 0
}

// NaturalVersionKey is the natural sort key of a version string.
func NaturalVersionKey(version string) NaturalKey {
	key := NaturalKey{}
	last := 0
	for _, bounds := range numericPartRegexp.FindAllStringIndex(version, -1) {
		if bounds[0] > last {
			key = append(key, NaturalPart{Text: strings.ToLower(version[last:bounds[0]])})
		}
		number, err := strconv.Atoi(version[bounds[0]:bounds[1]])
		if err != nil {
			key = append(key, NaturalPart{Text: strings.ToLower(version[bounds[0]:bounds[1]])})
		} else {
			key = append(key, NaturalPart{Numeric: true, Number: number})
		}
		last = bounds[1]
	}
	if last < len(version) {
		key = append(key, NaturalPart{Text: strings.ToLower(version[last:])})
	}
	return key
}

func compareNumberSlices(left, right []int, width int) int {
	for i := 0; i < width; i++ {
		valueLeft, valueRight := 0, 0
		if i < len(left) {
			valueLeft = left[i]
		}
		if i < len(right) {
			valueRight = right[i]
		}
		switch {
		case valueLeft > valueRight:
			return 1
		case valueLeft < valueRight:
			return -1
		}
	}
	return 0
}
