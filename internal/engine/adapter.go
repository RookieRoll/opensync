package engine

import (
	"context"
	"fmt"
	"time"

	"opensync/internal/openlist"
)

// openlistAdapter gives the remote client the engine-level surface. Rename and
// relocate are server-side copy/move tasks on an external instance, so the
// engine asks for those instead of a file-level rename.
type openlistAdapter struct {
	client *openlist.Client
}

func newOpenListAdapter(client *openlist.Client) Client {
	return &openlistAdapter{client: client}
}

func (a *openlistAdapter) User() string { return a.client.User }

func (a *openlistAdapter) OpenListID() int64 { return a.client.OpenListID }

func (a *openlistAdapter) FileListDetail(ctx context.Context, path string, useCache int, scanInterval time.Duration, spec openlist.Matcher, rootPath string) (map[string]openlist.Detail, error) {
	return a.client.FileListDetail(ctx, path, useCache, scanInterval, spec, rootPath)
}

func (a *openlistAdapter) FileList(ctx context.Context, path string, useCache int, scanInterval time.Duration, spec openlist.Matcher, rootPath string) (map[string]any, error) {
	return a.client.FileList(ctx, path, useCache, scanInterval, spec, rootPath)
}

func (a *openlistAdapter) FilePathList(ctx context.Context, path string) ([]openlist.PathRef, error) {
	return a.client.FilePathList(ctx, path)
}

func (a *openlistAdapter) FileDetail(ctx context.Context, directory, name string) (*openlist.Detail, error) {
	return a.client.FileDetail(ctx, directory, name)
}

func (a *openlistAdapter) Mkdir(ctx context.Context, path string) error {
	return a.client.Mkdir(ctx, path, 0)
}

func (a *openlistAdapter) DeleteFile(ctx context.Context, path string, names []string) error {
	return a.client.DeleteFile(ctx, path, names, 0)
}

func (a *openlistAdapter) CopyFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error) {
	return a.client.CopyFile(ctx, sourceDir, destinationDir, name)
}

func (a *openlistAdapter) MoveFile(ctx context.Context, sourceDir, destinationDir, name string) (string, error) {
	return a.client.MoveFile(ctx, sourceDir, destinationDir, name)
}

func (a *openlistAdapter) RelocateFile(ctx context.Context, source, destination string) (string, error) {
	return "", fmt.Errorf("%w: an external engine relocates through copy or move tasks", ErrNotImplemented)
}

func (a *openlistAdapter) RenameFile(ctx context.Context, path, name string) (string, error) {
	return "", fmt.Errorf("%w: an external engine renames through copy or move tasks", ErrNotImplemented)
}

func (a *openlistAdapter) TaskInfo(ctx context.Context, taskID string) (openlist.Task, error) {
	return a.client.TaskInfo(ctx, taskID)
}

func (a *openlistAdapter) CopyTaskDone(ctx context.Context) ([]openlist.Task, error) {
	return a.client.CopyTaskDone(ctx)
}

func (a *openlistAdapter) CopyTaskUnDone(ctx context.Context) ([]openlist.Task, error) {
	return a.client.CopyTaskUnDone(ctx)
}

func (a *openlistAdapter) CopyTaskRetry(ctx context.Context, taskID string) error {
	return a.client.CopyTaskRetry(ctx, taskID)
}

func (a *openlistAdapter) CopyTaskClearSucceeded(ctx context.Context) error {
	return a.client.CopyTaskClearSucceeded(ctx)
}

func (a *openlistAdapter) CopyTaskDelete(ctx context.Context, taskID string) error {
	return a.client.CopyTaskDelete(ctx, taskID)
}

func (a *openlistAdapter) CopyTaskCancel(ctx context.Context, taskID string) error {
	return a.client.CopyTaskCancel(ctx, taskID)
}

func (a *openlistAdapter) CheckWait(ctx context.Context, path string, scanInterval time.Duration) {
	a.client.CheckWait(ctx, path, scanInterval)
}
