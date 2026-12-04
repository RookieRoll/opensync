package scheduler

import "opensync/internal/jobs"

// ReadTaskItems holds the same lock order as RetryFiles. The callback may read
// the repository, but must not call back into the registry.
func (r *Registry) ReadTaskItems(jobID, taskID int64, read func(map[jobs.ItemKey]jobs.Item, []map[string]any, bool) error) error {
	r.retryMu.Lock()
	defer r.retryMu.Unlock()
	r.mu.Lock()
	state := r.entries[jobID]
	r.mu.Unlock()
	if state == nil {
		return read(nil, nil, false)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.taskID != taskID {
		return read(nil, nil, false)
	}
	var queued []map[string]any
	if queue := r.retries[jobID]; queue != nil && queue.id == taskID && !queue.closed {
		queued = queue.items
	}
	return read(state.items, queued, true)
}
