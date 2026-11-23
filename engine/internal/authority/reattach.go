package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"

	"dev.vilox/engine/internal/store"
)

type connectionCall struct {
	expected contracts.Device
	done     chan struct{}
	device   contracts.Device
	err      error
}

// A temporary carrier is shared by all callers of the same device. Waiting
// does not acquire another route, extend an action deadline or resend an input.
func (a *Authority) Reattach(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
	if err := ctx.Err(); err != nil {
		return expected, err
	}
	a.mu.Lock()
	if call := a.connections[expected.DeviceID]; call != nil {
		a.mu.Unlock()
		if !sameRecoveryGeneration(expected, call.expected) {
			return expected, errors.New("NATIVE_OWNER_CHANGED")
		}
		select {
		case <-ctx.Done():
			return expected, ctx.Err()
		case <-call.done:
		}
		current, err := a.Device(ctx, expected.DeviceID)
		if err != nil {
			return current, err
		}
		if !sameRecoveryGeneration(expected, current) {
			return current, errors.New("NATIVE_OWNER_CHANGED")
		}
		if current.HoldID != "" {
			if _, err := a.Hold(ctx, current.HoldID, workspace); err != nil {
				return current, err
			}
		}
		return current, call.err
	}
	call := &connectionCall{expected: expected, done: make(chan struct{})}
	a.connections[expected.DeviceID] = call
	a.mu.Unlock()
	call.device, call.err = a.reattach(ctx, workspace, expected)
	a.mu.Lock()
	delete(a.connections, expected.DeviceID)
	close(call.done)
	a.mu.Unlock()
	if call.err == nil && a.ConnectionChanged != nil && call.device.ConnectionGeneration != "" &&
		call.device.ConnectionGeneration != expected.ConnectionGeneration {
		a.ConnectionChanged(call.device)
	}
	return call.device, call.err
}

func (a *Authority) reattach(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
	lock := a.lane(expected.DeviceID)
	lock.Lock()
	d, e := a.Device(ctx, expected.DeviceID)
	if e != nil {
		lock.Unlock()
		return d, e
	}
	if !sameRecoveryGeneration(expected, d) {
		lock.Unlock()
		return expected, errors.New("NATIVE_OWNER_CHANGED")
	}
	source, e := a.completedPreparationBinding(ctx, d)
	if e != nil {
		lock.Unlock()
		return d, e
	}
	if d.HoldID != "" {
		if _, e = a.Hold(ctx, d.HoldID, workspace); e != nil {
			lock.Unlock()
			return d, e
		}
	}
	provider, ok := a.providers[d.Platform].(interface {
		Reattach(context.Context, contracts.Device, contracts.PreparationRecord) (contracts.Device, error)
	})
	if !ok {
		lock.Unlock()
		return d, errors.New("NATIVE_REATTACH_UNSUPPORTED")
	}
	// Reconnecting can restore this preparation's lost debug forward. Reserve
	// its existing lifecycle while that effect runs. Cleanup cancels and waits
	// for the real adapter return before it can close the original resource;
	// the final generation check alone would only guard publication of ready.
	bound, cancel := context.WithCancel(ctx)
	call := &preparationCall{cancel: cancel, done: make(chan struct{})}
	a.mu.Lock()
	if a.preparations[source.PreparationID] != nil {
		a.mu.Unlock()
		lock.Unlock()
		cancel()
		return d, errors.New("PREPARATION_OPERATION_IN_PROGRESS")
	}
	a.preparations[source.PreparationID] = call
	a.mu.Unlock()
	d.Control = contracts.DeviceControl{Status: "reconnecting", CheckedAt: store.Now(), Basis: "resolving the current carrier for the existing executor", SessionID: d.SessionID}
	if err := a.saveDeviceFacts(ctx, d, nil, "device.connection_changed"); err != nil {
		lock.Unlock()
		a.finishPreparation(source.PreparationID, call)
		return d, err
	}
	lock.Unlock()
	defer a.finishPreparation(source.PreparationID, call)
	reconnected := false
	defer func() {
		if !reconnected {
			a.connectionFailed(context.WithoutCancel(ctx), d)
		}
	}()
	attached, e := provider.Reattach(bound, d, source)
	if e != nil {
		return d, e
	}
	if e := bound.Err(); e != nil {
		return d, e
	}
	lock.Lock()

	current, e := a.Device(ctx, d.DeviceID)
	if e != nil {
		lock.Unlock()
		return current, e
	}
	if !sameRecoveryGeneration(d, current) || !sameRecoveryGeneration(d, attached) {
		lock.Unlock()
		return current, errors.New("NATIVE_OWNER_CHANGED")
	}
	source, e = a.completedPreparationBinding(ctx, current)
	if e != nil {
		lock.Unlock()
		return current, e
	}
	if current.Readiness == nil {
		current.Readiness = map[string]contracts.Readiness{}
	}
	current.Readiness["program"] = attached.Readiness["program"]
	current.Readiness["boot"] = attached.Readiness["boot"]
	current.BootIdentity, current.ConnectionGeneration = attached.BootIdentity, attached.ConnectionGeneration
	current.Control = readyControl(current, "same executor reattached through its pinned native connection")
	if attached.Control.Status == "needs_attention" {
		current.Control = attached.Control
	}
	source.CandidateDevice = current
	source.BindingProof["connectionGeneration"] = current.ConnectionGeneration
	source.BindingProof["bootIdentity"] = current.BootIdentity
	source.BindingProof["bootIdentitySource"] = ""
	source.BindingProof["bootIdentityError"] = ""
	if boot := current.Readiness["boot"]; boot.Status == "ready" {
		source.BindingProof["bootIdentitySource"] = boot.Basis
	} else {
		source.BindingProof["bootIdentityError"] = boot.Basis
	}
	err := a.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: current.DeviceID, Value: current}, {Kind: "preparation", ID: source.PreparationID, Workspace: source.WorkspaceID, Value: source}}, "device.connection_changed", current.DeviceID, map[string]any{"connectionGeneration": current.ConnectionGeneration})
	lock.Unlock()
	if err != nil {
		return current, err
	}
	reconnected = true
	return current, nil
}

func (a *Authority) connectionFailed(ctx context.Context, expected contracts.Device) {
	lock := a.lane(expected.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	var current contracts.Device
	revision, err := a.Store.Get(ctx, "device", expected.DeviceID, &current)
	if err != nil || !sameRecoveryGeneration(expected, current) || current.Control != expected.Control {
		return
	}
	current.Control.Status = "disconnected"
	current.Control.CheckedAt = store.Now()
	current.Control.Basis = "the current carrier could not reach the original executor; inputs were not replayed"
	if _, err := a.completedPreparationBinding(ctx, current); err != nil {
		current.Control.Status = "needs_attention"
		current.Control.Basis = "the executor preparation is no longer complete"
	}
	_ = a.saveDeviceFacts(ctx, current, &revision, "device.connection_changed")
}
