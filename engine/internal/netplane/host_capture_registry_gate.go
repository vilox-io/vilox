package netplane

import (
	"context"
	"errors"
	"sync"

	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"dev.vilox/engine/internal/store"
)

// hostCaptureRegistryGate serializes changes to the one host-wide provider
// registry. Capture traffic and per-entry journals remain independent. A holder
// never waits for a provider child: external authorization completes after the
// dispatch admission. Where present, the lock order is the exact capture lock,
// this gate, the registry mutex, then the listener mutex. The one exception is
// waitHostCaptureRegistryIdle, which snapshots dispatch admission under the gate
// and registry mutex, then takes the exited predecessor's capture lock after
// releasing both.
type hostCaptureRegistryGate struct {
	mu      sync.Mutex
	held    bool
	waiters []*hostCaptureRegistryWaiter
}

type hostCaptureRegistryWaiter struct {
	ready   chan struct{}
	granted bool
}

func (g *hostCaptureRegistryGate) acquire(ctx context.Context) (func(), error) {
	g.mu.Lock()
	if !g.held && len(g.waiters) == 0 {
		g.held = true
		g.mu.Unlock()
		return g.release, nil
	}
	waiter := &hostCaptureRegistryWaiter{ready: make(chan struct{})}
	g.waiters = append(g.waiters, waiter)
	g.mu.Unlock()

	select {
	case <-waiter.ready:
		return g.release, nil
	case <-ctx.Done():
		g.mu.Lock()
		if waiter.granted {
			g.releaseLocked()
		} else {
			for i, candidate := range g.waiters {
				if candidate == waiter {
					g.waiters = append(g.waiters[:i], g.waiters[i+1:]...)
					break
				}
			}
		}
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (g *hostCaptureRegistryGate) release() {
	g.mu.Lock()
	g.releaseLocked()
	g.mu.Unlock()
}

// Called with g.mu held. Ownership transfers directly to the next waiter.
func (g *hostCaptureRegistryGate) releaseLocked() {
	if !g.held {
		return
	}
	if len(g.waiters) == 0 {
		g.held = false
		return
	}
	next := g.waiters[0]
	g.waiters = g.waiters[1:]
	next.granted = true
	close(next.ready)
}

// waitHostCaptureRegistryIdle joins the exact persisted membership owner before
// allowing a new mutation. It acquires neither the gate nor the registry mutex
// while the provider child may be waiting for authorization. A canceled waiter
// leaves no intent behind; once an operation was dispatched, this path only
// queries and settles that original operation, under its owner's capture lock
// so the owner's own record writes never race with the settlement. No caller
// holds the capture lock of a registry mutation owner: that owner has a pending
// operation and is never itself about to launch another one.
func (n *Netplane) waitHostCaptureRegistryIdle(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Join dispatch admission before reading its descriptor. The durable
		// intent precedes the child's process identity and exit observer.
		// Release the gate before joining that child or locking its capture.
		release, err := n.hostCaptureRegistryGate.acquire(ctx)
		if err != nil {
			return err
		}
		var registry hostCaptureRegistry
		n.hostCaptureRegistryMu.Lock()
		_, err = n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
		if errors.Is(err, store.ErrNotFound) {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return nil
		}
		if err != nil {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return err
		}
		if registry.MutationID == "" && registry.MutationCaptureID == "" {
			n.hostCaptureRegistryMu.Unlock()
			release()
			if registry.State == "stopping" {
				return errHostCaptureRegistryMutationPending
			}
			return nil
		}
		if registry.MutationID == "" || registry.MutationCaptureID == "" {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return errHostCaptureRegistryMutationPending
		}
		// Shutdown and source retirement are settled by their owning capture's
		// close path, which also owns the final source/evidence settlement.
		if registry.State == "stopping" {
			n.hostCaptureRegistryMu.Unlock()
			release()
			return errHostCaptureRegistryMutationPending
		}

		captureID, operationID := registry.MutationCaptureID, registry.MutationID
		var owner hostCaptureRecord
		_, err = n.DB.Get(ctx, "host_capture", captureID, &owner)
		n.hostCaptureRegistryMu.Unlock()
		release()
		if err != nil {
			return err
		}
		if owner.ID != captureID || owner.Pending == "" || owner.ConfigureOperation == nil || owner.OperationRequest == nil ||
			owner.ConfigureOperation.ID != operationID || owner.OperationRequest.OperationID != operationID ||
			owner.OperationRequest.Action != owner.Pending || owner.ConfigureOperation.Action != owner.Pending ||
			owner.Registry.RegistryID != registry.Identity.RegistryID || owner.Registry.RegistryEpoch != registry.Identity.RegistryEpoch ||
			owner.ConfigureOperation.Registry != registry.Identity || owner.OperationRequest.Registry != registry.Identity {
			return errors.New("HOST_CAPTURE_REGISTRY_OWNER_UNCONFIRMED")
		}
		if err = owner.Component.WaitConfigure(ctx, *owner.ConfigureOperation); err != nil {
			return err
		}
		if err = n.settleHostCaptureRegistryOwner(ctx, captureID, operationID); err != nil {
			return err
		}
	}
}

// The predecessor's child has exited, so the owner's capture lock is held only
// for its short settlement. An owner that already settled the operation under
// that lock leaves the registry idle; if the registry still names it, the next
// pass reports the unconfirmed owner. A proven pre-effect rejection is a settled
// predecessor whose exact error remains on the owner record.
func (n *Netplane) settleHostCaptureRegistryOwner(ctx context.Context, captureID, operationID string) error {
	unlock := n.lockHostCapture(captureID)
	defer unlock()
	var owner hostCaptureRecord
	if _, err := n.DB.Get(ctx, "host_capture", captureID, &owner); err != nil {
		return err
	}
	if owner.ConfigureOperation == nil || owner.ConfigureOperation.ID != operationID || owner.Pending == "" {
		return nil
	}
	err := n.reconcileHostCaptureOperation(ctx, &owner)
	var rejected *iossimcapture.ConfigureBeforeEffectsError
	if errors.As(err, &rejected) {
		return nil
	}
	return err
}
