// Package scheduler owns job timing and run admission: it replaces the parts of
// service/syncJob/jobClient.py that decide when a job runs, whether a run may
// start, and how a stopped run ends.
//
// Time is injectable through Clock so tests never sleep: production passes the
// real clock, tests pass a manual one.
package scheduler

import (
	"sync"
	"time"
)

// Clock supplies the current time. Interval and cron triggers are computed from
// it, and every task row timestamp comes from it.
type Clock interface {
	Now() time.Time
}

// RealClock is the production clock.
type RealClock struct{}

// Now returns the wall-clock time.
func (RealClock) Now() time.Time { return time.Now() }

// ManualClock is a settable clock for tests.
type ManualClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewManualClock starts a manual clock at the given instant.
func NewManualClock(at time.Time) *ManualClock { return &ManualClock{now: at} }

// Now returns the current manual time.
func (c *ManualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Set moves the clock.
func (c *ManualClock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

// Advance moves the clock forward by d.
func (c *ManualClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}
