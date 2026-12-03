package syncing

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCopyQuotasSharedByDestination(t *testing.T) {
	var quotas copyQuotas
	target := copyTarget{engineID: 1, mountID: 2}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	first, err := quotas.acquire(ctx, target, 1)
	if err != nil {
		t.Fatal(err)
	}

	// An occupied target must not consume slots on another mount or engine.
	for _, other := range []copyTarget{{engineID: 1, mountID: 3}, {engineID: 2, mountID: 2}} {
		release, err := quotas.acquire(ctx, other, 1)
		if err != nil {
			t.Fatal(err)
		}
		release()
	}

	wait, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if _, err := quotas.acquire(wait, target, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("occupied destination: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		release, err := quotas.acquire(ctx, target, 1)
		if err == nil {
			release()
		}
		done <- err
	}()
	first()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(quotas.targets) != 0 {
		t.Fatal("idle destinations still tracked")
	}
}
