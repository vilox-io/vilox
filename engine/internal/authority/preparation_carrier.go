package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// Lifecycle work can select a current debug carrier without attaching or
// replacing the original native source. Inventory itself never makes this CAS.
// An existing close reservation is reused; a plan reserves only its read scope.
func (a *Authority) resolvePreparationCarrier(ctx context.Context, expected contracts.Device, source contracts.PreparationRecord, closing *preparationCall) (contracts.Device, error) {
	resolver, ok := a.providers[expected.Platform].(providers.PreparationCarrierResolver)
	if !ok {
		return expected, nil
	}
	lock := a.lane(expected.DeviceID)
	lock.Lock()
	var current contracts.Device
	_, err := a.Store.Get(ctx, "device", expected.DeviceID, &current)
	bound := ctx
	owned := closing
	if err == nil {
		a.mu.Lock()
		if a.preparations[source.PreparationID] != closing {
			err = errors.New("PREPARATION_OPERATION_IN_PROGRESS")
		} else if closing == nil {
			var cancel context.CancelFunc
			bound, cancel = context.WithCancel(ctx)
			owned = &preparationCall{cancel: cancel, done: make(chan struct{})}
			a.preparations[source.PreparationID] = owned
		}
		a.mu.Unlock()
	}
	lock.Unlock()
	if err != nil {
		return expected, err
	}
	if closing == nil {
		defer a.finishPreparation(source.PreparationID, owned)
	}
	selected, err := resolver.ResolvePreparationCarrier(bound, current)
	if err != nil {
		return expected, err
	}
	if err := bound.Err(); err != nil {
		return expected, err
	}
	if selected.DebugTarget == "" {
		return expected, errors.New("PREPARATION_CARRIER_IDENTITY_CHANGED")
	}
	lock.Lock()
	defer lock.Unlock()
	var latest contracts.Device
	deviceRevision, err := a.Store.Get(ctx, "device", current.DeviceID, &latest)
	a.mu.Lock()
	reserved := a.preparations[source.PreparationID] == owned
	a.mu.Unlock()
	if err == nil && !reserved {
		err = errors.New("PREPARATION_OPERATION_IN_PROGRESS")
	}
	if err != nil {
		return expected, err
	}
	if selected.DebugTarget != current.DebugTarget {
		if latest.HoldID != "" || latest.ActiveInputID != "" {
			return expected, errors.New("DEVICE_BUSY")
		}
		latest.DebugTarget = selected.DebugTarget
		latest.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "current debug carrier selected for preparation lifecycle; native connection remains unqualified", SessionID: latest.SessionID}
	}
	if selected.DebugTarget == current.DebugTarget {
		return latest, nil
	}
	docs := []store.Doc{{Kind: "device", ID: current.DeviceID, Value: latest, Expected: &deviceRevision}}
	err = a.Store.Batch(ctx, docs, "device.preparation_carrier_selected", current.DeviceID, map[string]any{"preparationId": source.PreparationID, "debugTarget": latest.DebugTarget})
	return latest, err
}
