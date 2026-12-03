package syncing

import (
	"context"
	"sync"
)

// copyTarget identifies an external engine or one of an internal engine's mounts.
type copyTarget struct {
	engineID, mountID int64
}

type copySlots struct {
	active  int
	changed chan struct{}
}

type copyQuotas struct {
	mu      sync.Mutex
	targets map[copyTarget]*copySlots
}

func (q *copyQuotas) acquire(ctx context.Context, target copyTarget, limit int) (func(), error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		slots := q.targets[target]
		if slots == nil {
			if q.targets == nil {
				q.targets = make(map[copyTarget]*copySlots)
			}
			slots = &copySlots{changed: make(chan struct{})}
			q.targets[target] = slots
		}
		if slots.active < limit {
			slots.active++
			return func() {
				q.mu.Lock()
				defer q.mu.Unlock()
				close(slots.changed)
				slots.active--
				if slots.active == 0 {
					delete(q.targets, target)
				} else {
					slots.changed = make(chan struct{})
				}
			}, nil
		}
		changed := slots.changed
		q.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		q.mu.Lock()
	}
}
