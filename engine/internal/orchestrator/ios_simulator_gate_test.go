package orchestrator

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestIOSSimulatorGateSerializesHolders(t *testing.T) {
	gate := &iosSimulatorGate{}
	first, err := gate.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	acquired := make(chan struct{})
	go func() {
		release, acquireErr := gate.acquire(context.Background())
		if acquireErr == nil {
			release()
		}
		close(acquired)
	}()

	select {
	case <-acquired:
		t.Fatal("second acquire must wait while the gate is held")
	case <-time.After(100 * time.Millisecond):
	}

	first()
	select {
	case <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatal("second acquire must proceed after release")
	}
}

func TestIOSSimulatorGateFIFOOrder(t *testing.T) {
	gate := &iosSimulatorGate{}
	first, err := gate.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	const waiters = 3
	order := make(chan int, waiters)
	var wg sync.WaitGroup
	for index := 0; index < waiters; index++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			release, acquireErr := gate.acquire(context.Background())
			if acquireErr != nil {
				return
			}
			order <- n
			release()
		}(index)
		// Stagger arrivals so the queue order matches goroutine index.
		time.Sleep(20 * time.Millisecond)
	}

	first()
	for want := 0; want < waiters; want++ {
		select {
		case got := <-order:
			if got != want {
				t.Fatalf("expected waiter %d, got %d", want, got)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("waiter %d never acquired the gate", want)
		}
	}
	wg.Wait()
}

func TestIOSSimulatorGateCancelledWaiterLeavesNoResidue(t *testing.T) {
	gate := &iosSimulatorGate{}
	first, err := gate.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, acquireErr := gate.acquire(ctx)
		done <- acquireErr
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if acquireErr := <-done; acquireErr == nil {
		t.Fatal("cancelled waiter must fail")
	}

	first()
	// The cancelled waiter must not consume the handoff: a fresh caller
	// acquires immediately.
	release, err := gate.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	release()
}
