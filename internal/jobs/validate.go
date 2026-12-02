// Package jobs is the job use-case layer: validation, the in-memory job
// registry, task lifecycle, groups, links and file-level retry.
//
// It replaces service/syncJob/jobService.py, jobGroups.py, jobLinks.py,
// taskService.py and fileRetry.py. The synchronous execution body
// (service/syncJob/jobClient.py: directory scanning, fingerprints, transfers) is
// behind the SyncRunner interface in runner.go and is implemented by a later
// slice; this package owns everything around it.
package jobs

import (
	"errors"
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"unicode"

	"opensync/internal/repository"
)

// maxGroupNameLength is jobGroups.MAX_GROUP_NAME_LENGTH.
const maxGroupNameLength = 64

// maxLinkMinutes mirrors the frozen 2147483647 bound on the delay.
const maxLinkMinutes = 2147483647

// Link conditions accepted by jobLinks._validate_rule.
const (
	LinkConditionFinished = "finished"
	LinkConditionSuccess  = "success"
)

// Validation errors carry a locale key so the HTTP layer can translate them.
type ValidationError struct{ Key string }

func (e *ValidationError) Error() string { return e.Key }

func validationError(key string) error { return &ValidationError{Key: key} }

// Error wraps a locale key as a validation error the HTTP layer can translate.
func Error(key string) error { return &ValidationError{Key: key} }

// IsValidation reports whether err is an expected validation failure.
func IsValidation(err error) bool {
	var target *ValidationError
	return errors.As(err, &target)
}

// NormalizeGroupName is jobGroups.normalizeGroupName.
func NormalizeGroupName(value any) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", validationError("job_group_invalid_name")
	}
	cleaned := strings.TrimSpace(text)
	if cleaned == "" || len([]rune(cleaned)) > maxGroupNameLength {
		return "", validationError("job_group_invalid_name")
	}
	for _, ch := range cleaned {
		if ch < 32 || ch == 127 || unicode.IsControl(ch) {
			return "", validationError("job_group_invalid_name")
		}
	}
	return cleaned, nil
}

// NormalizeGroupID is jobGroups.normalizeGroupId.
func NormalizeGroupID(value any, allowNone bool) (*int64, error) {
	if value == nil || value == "" {
		if allowNone {
			return nil, nil
		}
		return nil, validationError("job_group_invalid")
	}
	parsed, ok := parsePositiveID(value)
	if !ok {
		return nil, validationError("job_group_invalid")
	}
	return &parsed, nil
}

// NormalizeGroupFilter maps the list filter to nil (all), "ungrouped" or an id.
func NormalizeGroupFilter(value any) (any, error) {
	if value == nil || value == "" || value == "all" {
		return nil, nil
	}
	if text, ok := value.(string); ok && text == "ungrouped" {
		return "ungrouped", nil
	}
	id, err := NormalizeGroupID(value, false)
	if err != nil {
		return nil, err
	}
	return *id, nil
}

// NormalizeJobIDs is jobGroups.normalizeJobIds: it keeps order, drops duplicates
// and rejects anything that is not a positive integer.
func NormalizeJobIDs(value any, allowEmpty bool) ([]int64, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, validationError("job_group_invalid_jobs")
	}
	ids := make([]int64, 0, len(list))
	seen := map[int64]bool{}
	for _, item := range list {
		parsed, ok := parsePositiveID(item)
		if !ok {
			return nil, validationError("job_group_invalid_jobs")
		}
		if seen[parsed] {
			continue
		}
		seen[parsed] = true
		ids = append(ids, parsed)
	}
	if !allowEmpty && len(ids) == 0 {
		return nil, validationError("job_group_invalid_jobs")
	}
	return ids, nil
}

func parsePositiveID(value any) (int64, bool) {
	switch v := value.(type) {
	case bool:
		return 0, false
	case float64:
		if v != math.Trunc(v) || v <= 0 {
			return 0, false
		}
		return int64(v), true
	case int64:
		if v <= 0 {
			return 0, false
		}
		return v, true
	case int:
		if v <= 0 {
			return 0, false
		}
		return int64(v), true
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false
		}
		for _, ch := range trimmed {
			if ch < '0' || ch > '9' {
				return 0, false
			}
		}
		parsed, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil || parsed <= 0 {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

// NormalizeFileSize is jobService.normalizeFileSize: nil stays nil, booleans are
// rejected, integral values inside the SQLite range are accepted.
func NormalizeFileSize(value any) (*int64, error) {
	if value == nil {
		return nil, nil
	}
	if _, isBool := value.(bool); isBool {
		return nil, validationError("file_size_invalid")
	}
	var result int64
	switch v := value.(type) {
	case int64:
		result = v
	case int:
		result = int64(v)
	case float64:
		if v != math.Trunc(v) {
			return nil, validationError("file_size_invalid")
		}
		result = int64(v)
	case string:
		if v == "" {
			return nil, validationError("file_size_invalid")
		}
		for _, ch := range v {
			if ch < '0' || ch > '9' {
				return nil, validationError("file_size_invalid")
			}
		}
		parsed, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, validationError("file_size_invalid")
		}
		result = parsed
	default:
		return nil, validationError("file_size_invalid")
	}
	if result < 0 || result > repository.MaxSQLiteInteger {
		return nil, validationError("file_size_invalid")
	}
	return &result, nil
}

// NormalizeSourceMode is jobService.normalizeSourceMode.
func NormalizeSourceMode(value any) (int64, error) {
	if value == nil {
		return 0, nil
	}
	switch v := value.(type) {
	case bool:
		if v {
			return 1, nil
		}
		return 0, nil
	case float64:
		if v == 0 || v == 1 {
			return int64(v), nil
		}
	case int64:
		// JSON numbers reach the use cases as float64, but internal callers and the
		// scheduler already hold int64; both must be accepted.
		if v == 0 || v == 1 {
			return v, nil
		}
	case int:
		if v == 0 || v == 1 {
			return int64(v), nil
		}
	case string:
		if v == "0" {
			return 0, nil
		}
		if v == "1" {
			return 1, nil
		}
	}
	return 0, validationError("source_mode_invalid")
}

// JobInput is the mutable job description shared by the create and edit paths.
type JobInput struct {
	Values map[string]any
}

// jobTextKeys are cleaned exactly like cleanJobInput: trimmed, blank means nil.
var jobTextKeys = []string{"remark", "isCron", "exclude", "year", "month", "day", "week", "day_of_week",
	"hour", "minute", "second", "start_date", "end_date"}

// CleanJobInput is jobService.cleanJobInput: it normalizes the payload in place
// and validates the filter and path invariants.
func CleanJobInput(job map[string]any, overlaps func(a, b string) bool) error {
	// Column defaults are applied before validation, exactly like the frozen
	// cleanJobInput (which runs on the stored row shape, not on a sparse payload).
	for key, value := range map[string]any{"isCron": int64(0), "enable": int64(1), "method": int64(0)} {
		if _, ok := job[key]; !ok || job[key] == nil {
			job[key] = value
		}
	}

	// A manual-only job cannot be disabled; the frozen implementation forces it on.
	// The comparison is strict ("isCron == 2" in Python), so a string isCron does not
	// trigger it, and it runs before the blank-string rule below turns "2" into nil.
	if strictInt(job["isCron"]) == 2 && strictInt(job["enable"]) != 1 {
		job["enable"] = int64(1)
	}
	for key, value := range job {
		if text, ok := value.(string); ok {
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				job[key] = nil
			} else {
				job[key] = trimmed
			}
		}
	}
	if exclude, ok := job["exclude"].(string); ok {
		parts := strings.Split(exclude, ":")
		for i, part := range parts {
			parts[i] = strings.TrimSpace(part)
		}
		job["exclude"] = strings.Join(parts, ":")
	}
	if _, ok := job["minFileSize"]; !ok {
		job["minFileSize"] = nil
	}
	if _, ok := job["maxFileSize"]; !ok {
		job["maxFileSize"] = nil
	}
	if _, ok := job["sourceMode"]; !ok {
		job["sourceMode"] = 0
	}
	if _, ok := job["groupId"]; !ok {
		job["groupId"] = nil
	}
	minSize, err := NormalizeFileSize(job["minFileSize"])
	if err != nil {
		return err
	}
	maxSize, err := NormalizeFileSize(job["maxFileSize"])
	if err != nil {
		return err
	}
	sourceMode, err := NormalizeSourceMode(job["sourceMode"])
	if err != nil {
		return err
	}
	groupID, err := NormalizeGroupID(job["groupId"], true)
	if err != nil {
		return err
	}
	job["minFileSize"] = nullableIntValue(minSize)
	job["maxFileSize"] = nullableIntValue(maxSize)
	job["sourceMode"] = sourceMode
	job["groupId"] = nullableIntValue(groupID)

	srcPath, _ := job["srcPath"].(string)
	dstPath, _ := job["dstPath"].(string)
	if srcPath != "" && dstPath != "" {
		if overlaps == nil {
			overlaps = VirtualPathsOverlap
		}
		if err := ValidateJobPaths(srcPath, strings.Split(dstPath, ":"), overlaps); err != nil {
			return err
		}
	}
	if minSize != nil && maxSize != nil && *minSize > *maxSize {
		return validationError("file_size_range_invalid")
	}
	return nil
}

func nullableIntValue(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

// NormalizeVirtualPath is jobClient.normalizeVirtualPath: a conservative
// case-folded absolute POSIX path. It prevents aliases from bypassing the overlap
// checks even for case-insensitive backends.
func NormalizeVirtualPath(value string) string {
	replaced := strings.ReplaceAll(value, "\\", "/")
	normalized := path.Clean("/" + strings.TrimLeft(replaced, "/"))
	return strings.ToLower(normalized)
}

// VirtualPathsOverlap is jobClient.virtualPathsOverlap.
func VirtualPathsOverlap(first, second string) bool {
	a := NormalizeVirtualPath(first)
	b := NormalizeVirtualPath(second)
	return a == b || strings.HasPrefix(a, strings.TrimRight(b, "/")+"/") ||
		strings.HasPrefix(b, strings.TrimRight(a, "/")+"/")
}

// ValidateJobPaths is jobClient.validateJobPaths: a source may not overlap any
// destination, and no two destinations may overlap.
func ValidateJobPaths(source string, destinations []string, overlaps func(a, b string) bool) error {
	if overlaps == nil {
		overlaps = VirtualPathsOverlap
	}
	for _, target := range destinations {
		if overlaps(source, target) {
			return validationError("source_target_overlap")
		}
	}
	for i := 0; i < len(destinations); i++ {
		for j := i + 1; j < len(destinations); j++ {
			if overlaps(destinations[i], destinations[j]) {
				return validationError("destination_paths_overlap")
			}
		}
	}
	return nil
}

// IsFileSizeAllowed is jobClient.isFileSizeAllowed.
func IsFileSizeAllowed(fileSize int64, minFileSize, maxFileSize *int64) bool {
	if minFileSize != nil && fileSize < *minFileSize {
		return false
	}
	if maxFileSize != nil && fileSize > *maxFileSize {
		return false
	}
	return true
}

// jobScheduleError reports a missing interval or cron field the way jobClient
// raises them before registering a trigger.
func validateSchedule(job *repository.Job) error {
	switch job.IsCron {
	case 0:
		if job.Interval == nil {
			return validationError("interval_lost")
		}
		if strings.TrimSpace(fmt.Sprint(*job.Interval)) == "" {
			return validationError("interval_lost")
		}
	case 1:
		fields := []*string{job.Year, job.Month, job.Day, job.Week, job.DayOfWeek, job.Hour,
			job.Minute, job.Second, job.StartDate, job.EndDate}
		for _, field := range fields {
			if field != nil && strings.TrimSpace(*field) != "" {
				return nil
			}
		}
		return validationError("cron_lost")
	}
	return nil
}
