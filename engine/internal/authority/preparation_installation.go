package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"reflect"
)

func (a *Authority) checkpointPreparationInstallation(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, result providers.PreparationResult) (contracts.PreparationRecord, error) {
	if result.Device.DeviceID != "" || !reflect.DeepEqual(result.Device, contracts.Device{}) || len(result.Resources) != 0 {
		return r, errors.New("PREPARATION_INSTALLATION_INSPECTOR_MUTATION_INVALID")
	}
	if len(result.Binding) == 0 {
		return r, nil
	}
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID {
		return r, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	lock := a.lane(r.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	var current contracts.PreparationRecord
	revision, err := a.Store.Get(ctx, "preparation", r.PreparationID, &current)
	if err != nil {
		return r, err
	}
	if !reflect.DeepEqual(current, r) {
		return r, errors.New("PREPARATION_INSTALLATION_OWNER_REVISION_CHANGED")
	}
	if current.BindingProof == nil {
		current.BindingProof = map[string]any{}
	}
	for key, value := range result.Binding {
		current.BindingProof[key] = value
	}
	if err = a.commitPreparation(ctx, current, revision, nil, "device.preparation_installation_evidence"); err != nil {
		return r, err
	}
	// Round-trip through the authoritative encoding, so the later revision check
	// compares the same JSON-shaped values read by the surrounding close loop.
	_, err = a.Store.Get(ctx, "preparation", r.PreparationID, &current)
	return current, err
}
