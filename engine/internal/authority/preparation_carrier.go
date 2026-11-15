package authority

import (
	"context"
	"errors"
	"reflect"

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
	var record contracts.PreparationRecord
	revision := int64(0)
	if err == nil {
		revision, err = a.Store.GetInWorkspace(ctx, "preparation", source.PreparationID, source.WorkspaceID, &record)
	}
	if err == nil && (!sameReplacementGeneration(expected, current) || current.HoldID != expected.HoldID ||
		current.PreparationID != source.PreparationID || source.DeviceID != current.DeviceID || source.BaseDevice.PlatformIdentityRef != current.PlatformIdentityRef || !reflect.DeepEqual(record, source)) {
		err = errors.New("PREPARATION_CARRIER_OWNER_CHANGED")
	}
	if err == nil {
		_, err = a.replacementGuard(ctx, current.DeviceID)
	}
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
	// The provider may select the carrier only, never supply a different source,
	// boot, native session or generation as a side effect of discovery.
	originalTarget := selected.DebugTarget
	selected.DebugTarget = current.DebugTarget
	if !reflect.DeepEqual(selected, current) || originalTarget == "" {
		return expected, errors.New("PREPARATION_CARRIER_IDENTITY_CHANGED")
	}
	selected.DebugTarget = originalTarget
	lock.Lock()
	defer lock.Unlock()
	var latest contracts.Device
	deviceRevision, err := a.Store.Get(ctx, "device", current.DeviceID, &latest)
	if err == nil && (!sameReplacementGeneration(current, latest) || current.HoldID != latest.HoldID) {
		err = errors.New("PREPARATION_CARRIER_OWNER_CHANGED")
	}
	var guards []store.Doc
	if err == nil {
		guards, err = a.replacementGuard(ctx, current.DeviceID)
	}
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
		latest.Control = contracts.DeviceControl{Status: "needs_attention", CheckedAt: store.Now(), Basis: "current debug carrier selected for preparation lifecycle; native connection remains unqualified", SessionID: latest.SessionID}
	}
	// Even an unchanged carrier must not escape an intervening source revision.
	docs := []store.Doc{{Kind: "preparation", ID: source.PreparationID, Workspace: source.WorkspaceID, Expected: &revision, ReadOnly: true}}
	docs = append(docs, guards...)
	if selected.DebugTarget == current.DebugTarget {
		docs = append(docs, store.Doc{Kind: "device", ID: current.DeviceID, Expected: &deviceRevision, ReadOnly: true})
		return latest, a.Store.Batch(ctx, docs, "", "", nil)
	}
	docs = append(docs, store.Doc{Kind: "device", ID: current.DeviceID, Value: latest, Expected: &deviceRevision})
	err = a.Store.Batch(ctx, docs, "device.preparation_carrier_selected", current.DeviceID, map[string]any{"preparationId": source.PreparationID, "debugTarget": latest.DebugTarget})
	return latest, err
}
