package storage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Boundary blocks the server's own trees from every local operation, so a mount
// or the directory picker can never read configuration secrets or runtime data.
type Boundary struct {
	roots []string
}

// DefaultBoundary protects the working directory, its data directory, the
// executable directory and any extra roots from TAOSYNC_PROTECTED_DIRS.
func DefaultBoundary() *Boundary {
	roots := make([]string, 0, 8)
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, wd, filepath.Join(wd, "data"))
	}
	if executable, err := os.Executable(); err == nil {
		roots = append(roots, filepath.Dir(executable))
	}
	for _, extra := range strings.Split(os.Getenv("TAOSYNC_PROTECTED_DIRS"), string(os.PathListSeparator)) {
		if strings.TrimSpace(extra) != "" {
			roots = append(roots, strings.TrimSpace(extra))
		}
	}
	if runtime.GOOS == "linux" {
		roots = append(roots, "/proc", "/dev", "/sys")
	}
	return NewBoundary(roots...)
}

// NewBoundary protects exactly the given trees.
func NewBoundary(roots ...string) *Boundary {
	cleaned := make([]string, 0, len(roots))
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		resolved := CanonicalPath(root)
		cleaned = append(cleaned, resolved)
	}
	return &Boundary{roots: cleaned}
}

// Roots lists the protected trees (resolved).
func (b *Boundary) Roots() []string { return append([]string(nil), b.roots...) }

// Check rejects target when it is inside a protected tree, or, for a subtree
// operation, when a protected tree is inside target.
func (b *Boundary) Check(target string, subtree bool) error {
	candidate := CanonicalPath(target)
	for _, root := range b.roots {
		if within(candidate, root) {
			return &PathError{Key: "local_path_protected"}
		}
		if subtree && within(root, candidate) {
			return &PathError{Key: "local_path_protected"}
		}
	}
	return nil
}

// CanonicalPath resolves a path lexically and follows symlinks when possible.
// A missing leaf is resolved through its nearest existing parent so a mount root
// cannot be created inside a protected tree.
func CanonicalPath(value string) string {
	expanded := value
	if strings.HasPrefix(expanded, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = filepath.Join(home, strings.TrimPrefix(expanded, "~"))
		}
	}
	absolute, err := filepath.Abs(expanded)
	if err != nil {
		absolute = expanded
	}
	absolute = filepath.Clean(absolute)
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		return filepath.Clean(resolved)
	}
	parent := filepath.Dir(absolute)
	suffix := filepath.Base(absolute)
	for {
		resolved, err := filepath.EvalSymlinks(parent)
		if err == nil {
			return filepath.Join(resolved, suffix)
		}
		next := filepath.Dir(parent)
		if next == parent {
			return absolute
		}
		suffix = filepath.Join(filepath.Base(parent), suffix)
		parent = next
	}
}

func within(candidate, root string) bool {
	if candidate == "" || root == "" {
		return false
	}
	relative, err := filepath.Rel(foldPath(root), foldPath(candidate))
	if err != nil {
		return false
	}
	if relative == "." {
		return true
	}
	return !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && relative != ".."
}

func foldPath(value string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(value)
	}
	return value
}

// Denied reports whether err is a protected-path rejection.
func Denied(err error) bool { return errors.Is(err, ErrPathDenied) }

// IsNotExist reports a missing component.
func IsNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
