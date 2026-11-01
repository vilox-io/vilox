package authority

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNativeBudgetAllowsExplicitLongDeadlineAndRetainsDefaults(t *testing.T) {
	for _, milliseconds := range []int64{0, 200000} {
		started := time.Now()
		ctx, cancel, err := nativeBudget(context.Background(), milliseconds, 30000)
		if err != nil {
			t.Fatal(err)
		}
		deadline, ok := ctx.Deadline()
		cancel()
		expected := milliseconds
		if expected == 0 {
			expected = 30000
		}
		if !ok || deadline.Before(started.Add(time.Duration(expected)*time.Millisecond)) || deadline.After(time.Now().Add(time.Duration(expected)*time.Millisecond)) {
			t.Fatalf("budget %d: deadline %v", milliseconds, deadline)
		}
	}
}

func TestNativeBudgetHonorsCallerDeadlineAndCancellation(t *testing.T) {
	deadline := time.Now().Add(time.Hour)
	parent, stop := context.WithDeadline(context.Background(), deadline)
	defer stop()
	ctx, cancel, err := nativeBudget(parent, 7200000, 30000)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	actual, ok := ctx.Deadline()
	if !ok || !actual.Equal(deadline) {
		t.Fatalf("caller deadline lost: %v", actual)
	}
	stop()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("caller cancellation lost: %v", ctx.Err())
	}
}

func TestNativeBudgetRejectsOnlyInvalidOrUnrepresentableDurations(t *testing.T) {
	for _, milliseconds := range []int64{-1, int64((1<<63-1)/time.Millisecond) + 1} {
		if _, cancel, err := nativeBudget(context.Background(), milliseconds, 30000); err == nil {
			cancel()
			t.Fatalf("invalid duration accepted: %d", milliseconds)
		}
	}
}
