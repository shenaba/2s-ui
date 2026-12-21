package core

import (
	"context"
	"errors"
	"testing"
)

func TestStartIfSkipsSupersededConfig(t *testing.T) {
	c := NewCore()
	// Deliberately invalid data is never parsed once its admission is denied.
	if err := c.StartIf([]byte("not a config"), func() bool { return false }); !errors.Is(err, ErrStartCancelled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if c.IsRunning() || c.GetInstance() != nil || c.starting != nil {
		t.Fatal("a cancelled start left an instance or pending attempt")
	}
	// A refused attempt may not leak its cancellation into the next start.
	if err := c.StartIf([]byte("not a config"), func() bool { return true }); err == nil || errors.Is(err, ErrStartCancelled) {
		t.Fatalf("expected an ordinary parse error on the next attempt, got %v", err)
	}
}

func TestCancelStartEndsPendingContext(t *testing.T) {
	c := NewCore()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	c.starting = &startAttempt{cancel: cancel}
	c.CancelStart()
	if cause := context.Cause(ctx); !errors.Is(cause, ErrStartCancelled) {
		t.Fatalf("expected the pending context to end, got %v", cause)
	}
}
