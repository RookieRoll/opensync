package scheduler

import (
	"context"

	"opensync/internal/jobs"
	"opensync/internal/repository"
)

type retryQueue struct {
	ctx      context.Context
	id       int64
	current  int64
	progress float64
	items    []map[string]any
	ready    chan struct{}
	closed   bool
}

func (r *Registry) RetryFiles(jobID int64, req jobs.RetryRequest) (map[string]any, error) {
	r.retryMu.Lock()
	defer r.retryMu.Unlock()
	if queue := r.retries[jobID]; queue != nil {
		if queue.closed || queue.ctx.Err() != nil {
			return nil, ErrJobRunning
		}
		_, rows, err := r.store.ClaimFileRetries(req.TaskID, jobID, req.ItemID, &queue.id)
		if err != nil {
			return nil, err
		}
		queue.items = append(queue.items, rows...)
		return map[string]any{"id": queue.id, "count": len(rows)}, nil
	}
	admission, status := r.Admit(jobID)
	if admission == Updating {
		return nil, ErrUpdateBusy
	}
	if status == nil {
		if _, exists := r.Lookup(jobID); !exists {
			return nil, repository.ErrJobNotFound
		}
		return nil, ErrJobRunning
	}
	if admission != Admitted {
		return nil, ErrJobRunning
	}
	job := status.Snapshot()
	if job.Enable != 1 {
		r.Release(jobID)
		return nil, ErrDisabledJob
	}
	id, rows, err := r.store.ClaimFileRetries(req.TaskID, jobID, req.ItemID, nil)
	if err != nil || id == nil {
		r.Release(jobID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": nil, "count": 0}, nil
	}
	queue := &retryQueue{id: *id, items: rows, ready: make(chan struct{})}
	r.retries[jobID] = queue
	go func() {
		r.execute(context.Background(), job, *id, queue)
		r.retryMu.Lock()
		delete(r.retries, jobID)
		r.Release(jobID)
		r.retryMu.Unlock()
	}()
	<-queue.ready
	return map[string]any{"id": *id, "count": len(rows)}, nil
}

func (r *Registry) nextRetry(ctx context.Context, q *retryQueue) map[string]any {
	r.retryMu.Lock()
	defer r.retryMu.Unlock()
	if len(q.items) == 0 || ctx.Err() != nil {
		q.closed = true
		q.current = 0
		return nil
	}
	row := q.items[0]
	q.items = q.items[1:]
	q.progress = 0
	q.current, _ = row["id"].(int64)
	return row
}

func (r *Registry) QueuedRetries(jobID, taskID int64) []map[string]any {
	r.retryMu.Lock()
	defer r.retryMu.Unlock()
	q := r.retries[jobID]
	if q == nil || q.id != taskID || q.closed {
		return nil
	}
	rows := make([]map[string]any, 0, len(q.items))
	for _, old := range q.items {
		row := map[string]any{"taskId": taskID, "status": int64(0), "progress": 0}
		for _, key := range []string{"id", "srcPath", "dstPath", "fileName", "fileSize", "type", "isPath", "createTime"} {
			row[key] = old[key]
		}
		rows = append(rows, row)
	}
	return rows
}

func (r *Registry) LiveRetry(retryID, itemID int64) (map[string]any, bool) {
	r.retryMu.Lock()
	defer r.retryMu.Unlock()
	for _, q := range r.retries {
		if q.id != retryID || q.closed {
			continue
		}
		if q.current == itemID {
			return map[string]any{"queued": false, "progress": q.progress}, true
		}
		for _, row := range q.items {
			if row["id"] == itemID {
				return map[string]any{"queued": true, "progress": 0}, true
			}
		}
	}
	return nil, false
}
