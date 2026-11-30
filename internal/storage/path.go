package storage

import (
	"path"
	"strings"
)

// NormalizePath normalizes a virtual or driver-relative POSIX path safely.
// It rejects ".." components, so drivers only ever see normalized paths.
func NormalizePath(value string, allowRoot bool) (string, error) {
	value = strings.ReplaceAll(value, "\\", "/")
	if !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	parts := make([]string, 0, 8)
	for _, part := range strings.Split(value, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			return "", errorf("%w: path traversal is not allowed", ErrPathDenied)
		}
		parts = append(parts, part)
	}
	result := "/" + strings.Join(parts, "/")
	if result == "/" && !allowRoot {
		return "", errorf("%w: root path is not allowed", ErrPathDenied)
	}
	return result, nil
}

// MustNormalize normalizes a path, falling back to "/" for an invalid value.
func MustNormalize(value string) string {
	normalized, err := NormalizePath(value, true)
	if err != nil {
		return "/"
	}
	return normalized
}

// SplitPath splits a normalizable path into its parent and final component.
func SplitPath(value string) (string, string) {
	normalized, err := NormalizePath(value, false)
	if err != nil {
		return "/", path.Base(strings.ReplaceAll(value, "\\", "/"))
	}
	parent, name := path.Split(normalized)
	parent = strings.TrimSuffix(parent, "/")
	if parent == "" {
		parent = "/"
	}
	return parent, name
}

// ChildPath joins a directory with a validated single name component.
func ChildPath(directory, name string) (string, error) {
	normalized, err := NormalizePath(directory, true)
	if err != nil {
		return "", err
	}
	if err := ValidateName(name); err != nil {
		return "", err
	}
	return NormalizePath(path.Join(normalized, name), true)
}

// ValidateName rejects names that cannot be one path component.
func ValidateName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return errorf("%w", ErrInvalidName)
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 32 {
			return errorf("%w", ErrInvalidName)
		}
	}
	return nil
}
