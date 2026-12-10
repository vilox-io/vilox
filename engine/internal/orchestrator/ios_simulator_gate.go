package orchestrator

import (
	"context"
	"sync"
)

// iosSimulatorGate serializes capture acquisition across concurrent iOS
// simulator device batches. macOS exposes exactly one system proxy and the
// simulator network stack shares the Mac's loopback with no per-device proxy
// path, so two iOS simulators can never capture into separately attributable
// ledgers at the same time. Rather than failing the second batch, the gate
// queues it behind the in-flight one: capture correctness is preserved and
// every iOS simulator cell still completes, at the cost of simultaneity
// between iOS simulators only. Android, HarmonyOS and physical devices are
// unaffected and keep running concurrently.
type iosSimulatorGate struct {
	mu      sync.Mutex
	held    bool
	waiters []*iosSimulatorWaiter
}

// iosSimulatorWaiter is one queued acquire. served marks ownership handed off
// by release; the cancellation path reads it under the gate mutex, so a
// waiter can never be both granted and removed — the gate cannot leak.
type iosSimulatorWaiter struct {
	ready  chan struct{}
	served bool
}

// acquire blocks until the gate is free or ctx is done. The returned release
// function hands the gate to the next waiter in FIFO order. A caller whose
// context is cancelled while waiting leaves no waiter behind.
func (g *iosSimulatorGate) acquire(ctx context.Context) (func(), error) {
	g.mu.Lock()
	if !g.held && len(g.waiters) == 0 {
		g.held = true
		g.mu.Unlock()
		return g.release, nil
	}
	waiter := &iosSimulatorWaiter{ready: make(chan struct{})}
	g.waiters = append(g.waiters, waiter)
	g.mu.Unlock()

	select {
	case <-waiter.ready:
		return g.release, nil
	case <-ctx.Done():
		g.mu.Lock()
		for index, queued := range g.waiters {
			if queued == waiter {
				g.waiters = append(g.waiters[:index], g.waiters[index+1:]...)
				break
			}
		}
		if waiter.served {
			// Ownership was already handed to this waiter before the context
			// fired. Forward it so the gate is never stranded.
			g.handoffLocked()
		}
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

// release frees the gate, handing ownership to the oldest live waiter or
// marking the gate free when nobody is queued.
func (g *iosSimulatorGate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.handoffLocked()
}

// handoffLocked transfers ownership to the next queued waiter. Called with
// the gate mutex held. A waiter already cancelled away is dropped; a waiter
// that is still listening is granted the gate by closing its channel and the
// gate stays held. With no live waiter the gate becomes free.
func (g *iosSimulatorGate) handoffLocked() {
	for len(g.waiters) > 0 {
		next := g.waiters[0]
		g.waiters = g.waiters[1:]
		if next.served {
			// Ownership already passed here once; only possible after the
			// waiter cancelled and re-handed-off, so skip it.
			continue
		}
		next.served = true
		close(next.ready)
		return
	}
	g.held = false
}
