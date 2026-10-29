package authority

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestNativePollCountsReadTime(t *testing.T) {
	for _, test := range []struct {
		name string
		read time.Duration
		want time.Duration
	}{
		{"fast_read", 20 * time.Millisecond, 100 * time.Millisecond},
		{"interval_elapsed", 100 * time.Millisecond, 100 * time.Millisecond},
		{"slow_read", 250 * time.Millisecond, 250 * time.Millisecond},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				time.Sleep(test.read)
				if err := waitNativePoll(context.Background(), started); err != nil {
					t.Fatal(err)
				}
				if elapsed := time.Since(started); elapsed != test.want {
					t.Fatalf("poll took %s including read; want %s", elapsed, test.want)
				}
			})
		})
	}
}

func TestNativePollKeepsCallerDeadline(t *testing.T) {
	for _, read := range []time.Duration{20 * time.Millisecond, 250 * time.Millisecond} {
		t.Run(read.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
				defer cancel()
				started := time.Now()
				time.Sleep(read)
				if err := waitNativePoll(ctx, started); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("lost caller deadline: %v", err)
				}
				want := max(read, 50*time.Millisecond)
				if elapsed := time.Since(started); elapsed != want {
					t.Fatalf("deadline added a poll delay: %s, want %s", elapsed, want)
				}
			})
		})
	}
}

func TestNativePollStopsOnCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := time.Now()
		time.AfterFunc(50*time.Millisecond, cancel)
		time.Sleep(20 * time.Millisecond)
		if err := waitNativePoll(ctx, started); !errors.Is(err, context.Canceled) {
			t.Fatalf("lost caller cancellation: %v", err)
		}
		if elapsed := time.Since(started); elapsed != 50*time.Millisecond {
			t.Fatalf("cancellation delayed until next poll: %s", elapsed)
		}
	})
}
