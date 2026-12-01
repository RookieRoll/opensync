package sync

import (
	"strings"
	"time"
)

// Method values stored in the job row.
const (
	MethodAddOnly  = 0
	MethodFullSync = 1
	MethodMove     = 2
)

// Job is the persisted job row, reduced to what a sync run needs. The caller
// loads it from the repository and keeps the naming of the frozen columns.
//
//   - SrcPath, DstPaths are virtual mount paths ("<mount>/<dir>").
//   - UseCacheS, ScanIntervalS gate the source listing cache; UseCacheT,
//     ScanIntervalT gate the target listing cache.
//   - SourceMode 1 means the source is a directory kept in the snapshot table,
//     which allows an incremental run between periodic full comparisons.
//   - FullScanDays is the configured server.source_full_scan_days (or the
//     hours column divided by 24); <= 0 never forces a full compare.
//   - MinFileSize, MaxFileSize and Exclude keep the frozen filter order.
type Job struct {
	ID            int64
	SrcPath       string
	DstPaths      []string
	Method        int
	SourceMode    int
	UseCacheS     bool
	UseCacheT     bool
	ScanIntervalS time.Duration
	ScanIntervalT time.Duration
	Exclude       *Exclude
	MinFileSize   *int64
	MaxFileSize   *int64
	FullScanDays  float64
}

// Targets splits the persisted ':'-joined destination column, dropping empty
// entries the way the frozen code does.
func Targets(raw string) []string {
	out := make([]string, 0, 2)
	for _, item := range strings.Split(raw, ":") {
		if strings.TrimSpace(item) != "" {
			out = append(out, item)
		}
	}
	return out
}

// NormalizeRoot guarantees a single trailing slash, the frozen normalizeRoot.
func NormalizeRoot(path string) string {
	if strings.HasSuffix(path, "/") {
		return path
	}
	return path + "/"
}

// EntryLocation splits a relative path into the directory that holds it and the
// entry name, the frozen JobTask.entryLocation.
func EntryLocation(root, relative string) (directory, name string) {
	root = NormalizeRoot(root)
	if !strings.Contains(relative, "/") {
		return root, relative
	}
	cut := strings.LastIndex(relative, "/")
	return root + relative[:cut+1], relative[cut+1:]
}

// normalizeVirtualPath case-folds and normalizes a virtual path so aliases
// cannot slip past the overlap check (Local/SMB targets are case-insensitive).
func normalizeVirtualPath(path string) string {
	cleaned := strings.ReplaceAll(path, "\\", "/")
	cleaned = strings.TrimLeft(cleaned, "/")
	parts := make([]string, 0, 8)
	for _, part := range strings.Split(cleaned, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			if len(parts) > 0 {
				parts = parts[:len(parts)-1]
			}
		default:
			parts = append(parts, part)
		}
	}
	return strings.ToLower("/" + strings.Join(parts, "/"))
}

// PathsOverlap reports whether two virtual paths share a subtree, the frozen
// virtualPathsOverlap.
func PathsOverlap(first, second string) bool {
	a := normalizeVirtualPath(first)
	b := normalizeVirtualPath(second)
	return a == b || strings.HasPrefix(a, strings.TrimSuffix(b, "/")+"/") ||
		strings.HasPrefix(b, strings.TrimSuffix(a, "/")+"/")
}

// ValidatePaths refuses a source inside a target and two overlapping targets.
func ValidatePaths(source string, destinations []string) error {
	for _, target := range destinations {
		if PathsOverlap(source, target) {
			return Errorf(CodeSourceTargetOverlap)
		}
	}
	for i := 0; i < len(destinations); i++ {
		for j := i + 1; j < len(destinations); j++ {
			if PathsOverlap(destinations[i], destinations[j]) {
				return Errorf(CodeDestinationPathsOverlap)
			}
		}
	}
	return nil
}

// FileSizeAllowed applies the persisted min/max file size filter.
func (j Job) FileSizeAllowed(size int64) bool {
	if j.MinFileSize != nil && size < *j.MinFileSize {
		return false
	}
	if j.MaxFileSize != nil && size > *j.MaxFileSize {
		return false
	}
	return true
}

// HasSizeFilter reports whether a size filter is configured. A filtered target
// listing cannot prove a directory is empty, the frozen hasFileSizeFilter.
func (j Job) HasSizeFilter() bool { return j.MinFileSize != nil || j.MaxFileSize != nil }

// validate fixes the defaults the frozen JobClient applies to a new job.
func (j Job) validate() (Job, error) {
	if len(j.DstPaths) == 0 {
		return j, Errorf(CodeSourceTargetOverlap)
	}
	if err := ValidatePaths(j.SrcPath, j.DstPaths); err != nil {
		return j, err
	}
	return j, nil
}

func (r *Runner) validatedJob() (Job, error) {
	job, err := r.Job.validate()
	if err != nil {
		return job, err
	}
	client, ok := r.Client.(interface{ PathsOverlap(string, string) bool })
	if !ok {
		return job, nil
	}
	for i, dst := range job.DstPaths {
		if client.PathsOverlap(job.SrcPath, dst) {
			return job, Errorf(CodeSourceTargetOverlap)
		}
		for _, other := range job.DstPaths[:i] {
			if client.PathsOverlap(other, dst) {
				return job, Errorf(CodeDestinationPathsOverlap)
			}
		}
	}
	return job, nil
}
