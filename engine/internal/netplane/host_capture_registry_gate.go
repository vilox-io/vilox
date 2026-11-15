package netplane

import (
	"context"
	"errors"
	"sync"

	"dev.vilox/engine/internal/proxyroute/iossimcapture"
)

// hostCaptureRegistryGate serializes changes to the one host-wide provider
// registry. Capture traffic and per-entry journals remain independent. A holder
// never waits for a provider child: external authorization completes after the
// dispatch admission. Where present, the lock order is the exact capture lock,
// this gate, the registry mutex, then the listener mutex.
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
// queries and settles that original operation.
func (n *Netplane) waitHostCaptureRegistryIdle(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var registry hostCaptureRegistry
		n.hostCaptureRegistryMu.Lock()
		_, err := n.DB.Get(ctx, "host_capture_registry", hostCaptureRegistryID, &registry)
		n.hostCaptureRegistryMu.Unlock()
		if err != nil {
			return err
		}
		if registry.MutationID == "" && registry.MutationCaptureID == "" {
			if registry.State == "stopping" {
				return errHostCaptureRegistryMutationPending
			}
			return nil
		}
		if registry.MutationID == "" || registry.MutationCaptureID == "" {
			return errHostCaptureRegistryMutationPending
		}
		// Shutdown is resumed by finishHostCaptureLease, which owns the final
		// source/evidence settlement in addition to the provider operation.
		if registry.ShutdownOperation != nil {
			return errHostCaptureRegistryMutationPending
		}

		captureID, operationID := registry.MutationCaptureID, registry.MutationID
		var owner hostCaptureRecord
		if _, err = n.DB.Get(ctx, "host_capture", captureID, &owner); err != nil {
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
		if err = n.reconcileHostCaptureOperation(ctx, &owner); err != nil {
			settled, settleErr := n.hostCaptureOperationSettled(ctx, captureID, operationID)
			if settleErr != nil {
				return errors.Join(err, settleErr)
			}
			if settled {
				continue
			}
			// A proven pre-effect rejection is a settled predecessor. Its exact
			// error remains on the owner record; the next capture does not inherit it.
			var rejected *iossimcapture.ConfigureBeforeEffectsError
			if !errors.As(err, &rejected) {
				return err
			}
		}
	}
}

// Another waiter may have settled the shared predecessor after this waiter
// observed it. Accept only the exact durable operation record, never a later
// operation or a merely idle registry.
func (n *Netplane) hostCaptureOperationSettled(ctx context.Context, captureID, operationID string) (bool, error) {
	var owner hostCaptureRecord
	if _, err := n.DB.Get(ctx, "host_capture", captureID, &owner); err != nil {
		return false, err
	}
	if owner.ID != captureID {
		return false, errors.New("HOST_CAPTURE_REGISTRY_SETTLED_OWNER_UNCONFIRMED")
	}
	if owner.ConfigureOperation != nil && owner.ConfigureOperation.ID == operationID {
		return owner.Pending == "", nil
	}
	for _, previous := range owner.ConfigureHistory {
		if previous.ID == operationID {
			return true, nil
		}
	}
	return false, errors.New("HOST_CAPTURE_REGISTRY_SETTLED_OWNER_UNCONFIRMED")
}
