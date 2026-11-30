// Package apisession holds the Aliyun authorization sessions of one API process.
// Sessions are intentionally in memory: the frozen Python service behaved the same
// way, and a restart simply asks the client to authorize again.
package apisession

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	// ErrNotFound mirrors the frozen 404 for unknown, expired or already claimed sessions.
	ErrNotFound = errors.New("authorization session not found or expired")
	// ErrForbidden mirrors the frozen 403 for a wrong poll token.
	ErrForbidden = errors.New("invalid authorization session token")
	// ErrStateNotFound mirrors the frozen 400 for an unknown OAuth state.
	ErrStateNotFound = errors.New("authorization state not found or expired")
	// ErrTooMany mirrors the frozen 429 when one IP holds too many open sessions.
	ErrTooMany = errors.New("too many active authorization sessions")
	// ErrAlreadyClaimed mirrors the frozen 404 when a result was collected twice.
	ErrAlreadyClaimed = errors.New("authorization result was already claimed")
	// ErrAlreadyCompleted mirrors the frozen 500 when a callback repeats a session.
	ErrAlreadyCompleted = errors.New("authorization session is already completed")
)

const (
	statusPending    = "pending"
	statusAuthorized = "authorized"
	statusError      = "error"
	// claimedRetention keeps a claimed session briefly so late polls stay coherent.
	claimedRetention = 60 * time.Second
	maxErrorMessage  = 500
)

// Session is one authorization attempt. The exported fields are immutable once
// created; everything else is guarded by the session locks.
type Session struct {
	ID        string
	State     string
	PollToken string
	ClientIP  string
	CreatedAt time.Time
	ExpiresAt time.Time

	mu             sync.Mutex
	status         string
	errorMessage   string
	tokens         any
	claimed        bool
	providerSID    string
	providerStatus string

	providerMu sync.Mutex
}

// Info is a consistent snapshot of the mutable session state.
type Info struct {
	Status         string
	Error          string
	ProviderStatus string
	ProviderSID    string
	ExpiresAt      time.Time
}

// Info returns the current state of the session.
func (s *Session) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Info{
		Status:         s.status,
		Error:          s.errorMessage,
		ProviderStatus: s.providerStatus,
		ProviderSID:    s.providerSID,
		ExpiresAt:      s.ExpiresAt,
	}
}

// SetProviderSID records the upstream QR session id.
func (s *Session) SetProviderSID(sid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providerSID = sid
}

// SetProviderStatus records the last upstream QR status.
func (s *Session) SetProviderStatus(status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.providerStatus = status
}

// FailPending marks a pending session as failed; completed sessions are untouched.
func (s *Session) FailPending(message string) {
	if len(message) > maxErrorMessage {
		message = message[:maxErrorMessage]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == statusPending {
		s.status = statusError
		s.errorMessage = message
	}
}

// AuthorizeIfPending stores the tokens of a still pending session.
func (s *Session) AuthorizeIfPending(tokens any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == statusPending {
		s.tokens = tokens
		s.status = statusAuthorized
	}
}

// WithProviderLock serialises QR polling per session.
func (s *Session) WithProviderLock(run func()) {
	s.providerMu.Lock()
	defer s.providerMu.Unlock()
	run()
}

// Store keeps the sessions and the OAuth state index of one process.
type Store struct {
	TTL              time.Duration
	MaxSessionsPerIP int
	Clock            func() time.Time

	mu       sync.Mutex
	sessions map[string]*Session
	states   map[string]string
}

// New builds a store with the frozen defaults (300 second TTL, 10 sessions per IP).
func New(ttl time.Duration, maxSessionsPerIP int) *Store {
	return &Store{
		TTL:              ttl,
		MaxSessionsPerIP: maxSessionsPerIP,
		Clock:            time.Now,
		sessions:         map[string]*Session{},
		states:           map[string]string{},
	}
}

// Create registers a pending session for one client IP.
func (s *Store) Create(clientIP string) (*Session, error) {
	now := s.Clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	active := 0
	for _, item := range s.sessions {
		if item.ClientIP == clientIP && !item.claimed && item.ExpiresAt.After(now) {
			active++
		}
	}
	if active >= s.MaxSessionsPerIP {
		return nil, ErrTooMany
	}
	item := &Session{
		ID:        tokenURLSafe(24),
		State:     tokenURLSafe(32),
		PollToken: tokenURLSafe(32),
		ClientIP:  clientIP,
		CreatedAt: now,
		ExpiresAt: now.Add(s.TTL),
		status:    statusPending,
	}
	s.sessions[item.ID] = item
	s.states[item.State] = item.ID
	return item, nil
}

// Get resolves a session and always checks the poll token.
func (s *Store) Get(id, pollToken string) (*Session, error) { return s.get(id, pollToken, true) }

func (s *Store) get(id, pollToken string, checkToken bool) (*Session, error) {
	now := s.Clock()
	s.mu.Lock()
	s.cleanupLocked(now)
	item, found := s.sessions[id]
	s.mu.Unlock()
	if !found || !item.ExpiresAt.After(now) {
		return nil, ErrNotFound
	}
	if checkToken && subtle.ConstantTimeCompare([]byte(item.PollToken), []byte(pollToken)) != 1 {
		return nil, ErrForbidden
	}
	return item, nil
}

// ByState resolves a session from its OAuth state value.
func (s *Store) ByState(state string) (*Session, error) {
	s.mu.Lock()
	id, found := s.states[state]
	s.mu.Unlock()
	if !found {
		return nil, ErrStateNotFound
	}
	return s.get(id, "", false)
}

// Complete stores the tokens of a pending session reached through the callback flow.
func (s *Store) Complete(state string, tokens any) (*Session, error) {
	item, err := s.ByState(state)
	if err != nil {
		return nil, err
	}
	item.mu.Lock()
	defer item.mu.Unlock()
	if item.status != statusPending {
		return nil, ErrAlreadyCompleted
	}
	item.tokens = tokens
	item.status = statusAuthorized
	return item, nil
}

// Fail marks the session of an OAuth state as failed.
func (s *Store) Fail(state, message string) (*Session, error) {
	item, err := s.ByState(state)
	if err != nil {
		return nil, err
	}
	item.FailPending(message)
	return item, nil
}

// Claim hands the tokens to the client exactly once. A nil result with a nil error
// means the session is still pending.
func (s *Store) Claim(id, pollToken string) (any, error) {
	item, err := s.Get(id, pollToken)
	if err != nil {
		return nil, err
	}
	item.mu.Lock()
	if item.claimed {
		item.mu.Unlock()
		return nil, ErrAlreadyClaimed
	}
	if item.status == statusError {
		message := item.errorMessage
		item.mu.Unlock()
		if message == "" {
			message = "authorization failed"
		}
		return nil, errors.New(message)
	}
	if item.status != statusAuthorized || item.tokens == nil {
		item.mu.Unlock()
		return nil, nil
	}
	tokens := item.tokens
	item.tokens = nil
	item.claimed = true
	item.mu.Unlock()
	s.mu.Lock()
	delete(s.states, item.State)
	s.mu.Unlock()
	return tokens, nil
}

// Len reports how many sessions are currently tracked (used by tests and metrics).
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func (s *Store) cleanupLocked(now time.Time) {
	expired := []*Session{}
	for _, item := range s.sessions {
		if !item.ExpiresAt.After(now) || (item.claimed && now.Sub(item.CreatedAt) > claimedRetention) {
			expired = append(expired, item)
		}
	}
	for _, item := range expired {
		delete(s.sessions, item.ID)
		delete(s.states, item.State)
	}
}

func tokenURLSafe(size int) string {
	buffer := make([]byte, size)
	if _, err := rand.Read(buffer); err != nil {
		// crypto/rand only fails on a broken platform; the panic surfaces it instead of
		// issuing predictable tokens.
		panic(fmt.Sprintf("apisession: cannot read random bytes: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(buffer)
}
