package apisession

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

func newStore(clock *fakeClock) *Store {
	store := New(300*time.Second, 10)
	store.Clock = clock.Now
	return store
}

func TestClaimIsOneTime(t *testing.T) {
	clock := &fakeClock{now: time.Unix(100, 0)}
	store := newStore(clock)
	item, err := store.Create("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if tokens, err := store.Claim(item.ID, item.PollToken); err != nil || tokens != nil {
		t.Fatalf("a pending session must not yield tokens: %v", err)
	}
	if _, err := store.Complete(item.State, "tokens"); err != nil {
		t.Fatal(err)
	}
	tokens, err := store.Claim(item.ID, item.PollToken)
	if err != nil || tokens != "tokens" {
		t.Fatalf("first claim = %v, %v", tokens, err)
	}
	if _, err := store.Claim(item.ID, item.PollToken); !errors.Is(err, ErrAlreadyClaimed) {
		t.Fatalf("second claim = %v", err)
	}
}

func TestConcurrentClaimsYieldExactlyOneToken(t *testing.T) {
	clock := &fakeClock{now: time.Unix(100, 0)}
	store := newStore(clock)
	item, err := store.Create("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(item.State, "tokens"); err != nil {
		t.Fatal(err)
	}
	const racers = 32
	var waitGroup sync.WaitGroup
	results := make(chan error, racers)
	for index := 0; index < racers; index++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			tokens, err := store.Claim(item.ID, item.PollToken)
			if err != nil {
				results <- err
				return
			}
			if tokens == nil {
				results <- errors.New("claim returned no tokens")
			}
		}()
	}
	waitGroup.Wait()
	close(results)
	successes := racers - len(results)
	if successes != 1 {
		t.Fatalf("exactly one racer may claim the tokens, got %d (errors: %v)", successes, len(results))
	}
}

func TestExpiredSessionCannotBeRead(t *testing.T) {
	clock := &fakeClock{now: time.Unix(100, 0)}
	store := newStore(clock)
	item, err := store.Create("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(301 * time.Second)
	if _, err := store.Get(item.ID, item.PollToken); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session = %v", err)
	}
	if _, err := store.ByState(item.State); !errors.Is(err, ErrStateNotFound) {
		t.Fatalf("expired state = %v", err)
	}
}

func TestWrongPollTokenAndPerIPLimit(t *testing.T) {
	clock := &fakeClock{now: time.Unix(100, 0)}
	store := New(300*time.Second, 2)
	store.Clock = clock.Now
	item, err := store.Create("10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(item.ID, "nope"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("wrong token = %v", err)
	}
	if _, err := store.Create("10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create("10.0.0.1"); !errors.Is(err, ErrTooMany) {
		t.Fatalf("third session on one IP = %v", err)
	}
	if _, err := store.Create("10.0.0.2"); err != nil {
		t.Fatalf("another IP must still be allowed: %v", err)
	}
}

func TestCompletionAndFailureStateMachine(t *testing.T) {
	clock := &fakeClock{now: time.Unix(100, 0)}
	store := newStore(clock)
	item, err := store.Create("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(item.State, "tokens"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Complete(item.State, "again"); !errors.Is(err, ErrAlreadyCompleted) {
		t.Fatalf("repeated completion = %v", err)
	}
	second, err := store.Create("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Fail(second.State, "Aliyun authorization failed"); err != nil {
		t.Fatal(err)
	}
	tokens, err := store.Claim(second.ID, second.PollToken)
	if err == nil || tokens != nil || !strings.Contains(err.Error(), "Aliyun authorization failed") {
		t.Fatalf("claim after failure = %v, %v", tokens, err)
	}
	if got := second.Info().Status; got != "error" {
		t.Fatalf("status after failure = %q", got)
	}
	if _, err := store.Fail("unknown-state", "boom"); !errors.Is(err, ErrStateNotFound) {
		t.Fatalf("unknown state = %v", err)
	}
}
