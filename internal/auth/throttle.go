package auth

import (
	"sync"
	"time"
)

// PasswordThrottle reproduces service/system/userService.py's in-memory failure
// counter: per client key, at most 3 failures inside a 300 second window.
type PasswordThrottle struct {
	mu     sync.Mutex
	errs   map[string][]time.Time
	window time.Duration
	max    int
	now    func() time.Time
}

// NewPasswordThrottle returns a throttle with the frozen limits.
func NewPasswordThrottle() *PasswordThrottle {
	return &PasswordThrottle{errs: map[string][]time.Time{}, window: 300 * time.Second, max: 3, now: time.Now}
}

func throttleKey(clientKey string) string {
	if clientKey == "" {
		return "__global__"
	}
	return clientKey
}

// Check raises the frozen "too many attempts" error while the window is full.
func (p *PasswordThrottle) Check(clientKey string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	key := throttleKey(clientKey)
	for itemKey, times := range p.errs {
		kept := times[:0]
		for _, at := range times {
			if at.Add(p.window).Unix() >= now.Unix() {
				kept = append(kept, at)
			}
		}
		if len(kept) == 0 {
			delete(p.errs, itemKey)
			continue
		}
		p.errs[itemKey] = kept
	}
	if len(p.errs[key]) > p.max {
		return ErrTooManyAttempts
	}
	return nil
}

// Record notes one failed attempt.
func (p *PasswordThrottle) Record(clientKey string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := throttleKey(clientKey)
	p.errs[key] = append(p.errs[key], p.now())
}

// Clear forgets the history of one client key (empty clears everything).
func (p *PasswordThrottle) Clear(clientKey string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if clientKey == "" {
		p.errs = map[string][]time.Time{}
		return
	}
	delete(p.errs, throttleKey(clientKey))
}

// SetClock overrides the clock (tests only).
func (p *PasswordThrottle) SetClock(now func() time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = now
}
