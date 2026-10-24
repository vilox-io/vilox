package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (a *Authority) Reattach(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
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
	lock.Unlock()
	defer a.finishPreparation(source.PreparationID, call)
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
	if _, e = a.completedPreparationBinding(ctx, current); e != nil {
		lock.Unlock()
		return current, e
	}
	if current.Readiness == nil {
		current.Readiness = map[string]contracts.Readiness{}
	}
	current.Readiness["program"] = attached.Readiness["program"]
	current.Control = readyControl(current, "same executor reattached through its pinned native connection")
	err := a.Store.Put(ctx, "device", d.DeviceID, "", current)
	lock.Unlock()
	if err != nil {
		return current, err
	}
	return current, nil
}
