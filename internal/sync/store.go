package sync

import (
	"context"
	gosync "sync"
	"time"
)

// Store is the persistence port of the sync layer. Every method is one short
// write or read: this package never opens a transaction, so a transfer's
// network wait can never hold a database write lock.
type Store interface {
	// AddTaskItems appends finished item records to one task.
	AddTaskItems(ctx context.Context, items []Item) error
	// UpdateTaskStatus stores the final task status and its counters.
	UpdateTaskStatus(ctx context.Context, taskID int64, status int, errMsg *string, counts Counts) error
	// SourceSnapshot reads the committed source view of a job.
	SourceSnapshot(ctx context.Context, jobID int64) (Snapshot, error)
	// ReplaceSourceSnapshot commits a complete source view.
	ReplaceSourceSnapshot(ctx context.Context, jobID int64, entries []Entry, identity string, fullScan bool) error
	// CheckpointSourceFile advances one already delivered file.
	CheckpointSourceFile(ctx context.Context, jobID int64, entry Entry, identity string, dirs []Entry) error
	// SaveRetryResult records the outcome of a single-file retry.
	SaveRetryResult(ctx context.Context, taskID, itemID int64, status int, reason *Error) error
}

// MemoryStore keeps task records in memory. Tests use it, and a caller without a
// database can too; a real deployment passes the SQL store.
type MemoryStore struct {
	mutex     gosync.Mutex
	items     []Item
	tasks     map[int64]int
	snapshots map[int64]Snapshot
	retries   map[int64]int
	retryWhy  map[int64]*Error
}

// NewMemoryStore builds an empty in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{tasks: map[int64]int{}, snapshots: map[int64]Snapshot{}, retries: map[int64]int{}, retryWhy: map[int64]*Error{}}
}

// AddTaskItems implements Store.
func (s *MemoryStore) AddTaskItems(ctx context.Context, items []Item) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.items = append(s.items, items...)
	return nil
}

// UpdateTaskStatus implements Store.
func (s *MemoryStore) UpdateTaskStatus(ctx context.Context, taskID int64, status int, errMsg *string, counts Counts) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.tasks[taskID] = status
	return nil
}

// SourceSnapshot implements Store.
func (s *MemoryStore) SourceSnapshot(ctx context.Context, jobID int64) (Snapshot, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	snapshot, ok := s.snapshots[jobID]
	if !ok {
		return Snapshot{}, nil
	}
	entries := make([]Entry, len(snapshot.Entries))
	copy(entries, snapshot.Entries)
	snapshot.Entries = entries
	return snapshot, nil
}

// ReplaceSourceSnapshot implements Store.
func (s *MemoryStore) ReplaceSourceSnapshot(ctx context.Context, jobID int64, entries []Entry, identity string, fullScan bool) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	stored := make([]Entry, len(entries))
	copy(stored, entries)
	previous := s.snapshots[jobID]
	snapshot := Snapshot{Entries: stored, Initialized: true, Identity: identity}
	snapshot.FullScanTime = previous.FullScanTime
	if fullScan {
		snapshot.FullScanTime = time.Now().Unix()
	}
	s.snapshots[jobID] = snapshot
	return nil
}

// CheckpointSourceFile implements Store.
func (s *MemoryStore) CheckpointSourceFile(ctx context.Context, jobID int64, entry Entry, identity string, dirs []Entry) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	snapshot := s.snapshots[jobID]
	entries := make([]Entry, 0, len(snapshot.Entries)+1)
	replaced := false
	for _, item := range snapshot.Entries {
		if item.Path == entry.Path {
			entries = append(entries, entry)
			replaced = true
			continue
		}
		entries = append(entries, item)
	}
	if !replaced {
		entries = append(entries, entry)
	}
	snapshot.Entries = entries
	s.snapshots[jobID] = snapshot
	return nil
}

// SaveRetryResult implements Store.
func (s *MemoryStore) SaveRetryResult(ctx context.Context, taskID, itemID int64, status int, reason *Error) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.retries[itemID] = status
	s.retryWhy[itemID] = reason
	return nil
}

// Items returns every recorded item; tests read it to assert the records.
func (s *MemoryStore) Items() []Item {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	out := make([]Item, len(s.items))
	copy(out, s.items)
	return out
}

// TaskStatus returns the stored task status.
func (s *MemoryStore) TaskStatus(taskID int64) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.tasks[taskID]
}

// RetryReason returns the stored typed reason of an item retry.
func (s *MemoryStore) RetryReason(itemID int64) *Error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.retryWhy[itemID]
}

// RetryStatus returns the stored retry status of an item.
func (s *MemoryStore) RetryStatus(itemID int64) int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.retries[itemID]
}
