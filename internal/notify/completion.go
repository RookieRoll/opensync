package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"opensync/internal/jobs"
	"opensync/internal/repository"
	"opensync/internal/settings"
)

// TaskCompleted delivers the configured completion messages after the task has committed.
func (s *Service) TaskCompleted(ctx context.Context, catalogue *settings.Catalogue, lang string, job repository.Job, outcome jobs.Outcome, counts map[string]int64, stats map[string]any) error {
	providers, err := s.List(true)
	if err != nil || len(providers) == 0 {
		return err
	}
	status := outcome.Status
	empty := status == repository.TaskStatusSuccess && counts["allNum"] == 0
	if empty {
		status = repository.TaskStatusNothing
	}
	name := catalogue.TaskStatus(lang, status)
	if job.Remark != nil && *job.Remark != "" {
		name = *job.Remark + ": " + name
	}
	format := func(key string, args ...any) string { return catalogue.FormatPositional(lang, key, args...) }
	title := format("task_end_msg_title", name)
	content := format("task_end_msg_content", job.SrcPath, strings.ReplaceAll(job.DstPath, ":", "、"), counts["allNum"], counts["successNum"], counts["failNum"])
	if duration, ok := stats["duration"].(int64); ok {
		bytes, _ := stats["sumSize"].(int64)
		value := float64(bytes)
		units := []string{"B", "KB", "MB", "GB", "TB"}
		idx := 0
		for value >= 1024 && idx < len(units)-1 {
			value /= 1024
			idx++
		}
		content += format("task_end_msg_content_ext", format("hms", duration/3600, duration/60%60, duration%60), fmt.Sprintf("%.2f %s", value, units[idx]))
	}
	switch status {
	case repository.TaskStatusAborted, repository.TaskStatusTimeout, repository.TaskStatusManual:
		content += format("task_end_msg_error", name)
	case repository.TaskStatusFailed:
		if outcome.ErrMsg != nil {
			content += format("task_end_msg_error", catalogue.Text(lang, *outcome.ErrMsg))
		}
	}
	failed := status == repository.TaskStatusPartial || status == repository.TaskStatusTimeout || status == repository.TaskStatusFailed || counts["failNum"] > 0
	var failures []error
	for _, provider := range providers {
		if truthy(provider["onlyFailed"]) && !failed {
			continue
		}
		if err := s.Send(ctx, provider, title, content, empty); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
