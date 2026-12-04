package authority

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

var errPreparationUnsupported = errors.New("DEVICE_PREPARATION_UNSUPPORTED")

// PrepareDevice runs the platform's declared preparation steps and keeps the
// resulting execution connection in this process.
func (a *Authority) PrepareDevice(ctx context.Context, id string, preparation providers.Preparation) (providers.Prepared, error) {
	release, err := a.holdDevice(id, "studio")
	if err != nil {
		return providers.Prepared{}, err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return providers.Prepared{}, err
	}
	adapter, ok := a.providers[device.Platform].(providers.PreparationAdapter)
	if !ok {
		return providers.Prepared{}, errPreparationUnsupported
	}
	host := "studio"
	if provider, ok := a.providers[device.Platform].(interface{ StudioInstance() string }); ok {
		host = provider.StudioInstance()
	}
	record := contracts.PreparationRecord{
		PreparationID:   store.ID("prepare"),
		WorkspaceID:     preparation.WorkspaceID,
		DeviceID:        id,
		Kind:            "native",
		State:           "preparing",
		BaseDevice:      device,
		CandidateDevice: device,
		BindingProof:    map[string]any{},
		Parameters:      map[string]any{},
		StudioInstance:  host,
		CreatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
		UpdatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}
	record, err = adapter.PlanPreparation(ctx, record, preparation)
	if err != nil {
		return providers.Prepared{}, err
	}
	for index := range record.Steps {
		step := record.Steps[index].Kind
		a.emitPreparation(preparation.WorkspaceID, id, step, false, nil)
		result, err := adapter.ExecutePreparation(ctx, record, index)
		if err != nil {
			a.emitPreparation(preparation.WorkspaceID, id, step, true, err)
			return providers.Prepared{}, err
		}
		a.emitPreparation(preparation.WorkspaceID, id, step, true, nil)
		if result.Device.DeviceID != "" {
			record.CandidateDevice = result.Device
		}
		for key, value := range result.Binding {
			record.BindingProof[key] = value
		}
		record.Resources = append(record.Resources, result.Resources...)
	}
	prepared := providers.Prepared{
		Device:       record.CandidateDevice,
		BindingProof: record.BindingProof,
		Resources:    record.Resources,
	}
	prepared.Device.DeviceID = id
	prepared.Device.PreparationID = record.PreparationID
	a.rememberPrepared(prepared.Device)
	return prepared, nil
}

func (a *Authority) emitPreparation(workspace, deviceID, step string, done bool, err error) {
	if a.Emit == nil {
		return
	}
	event := map[string]any{
		"type":        "device.prepare",
		"workspaceId": workspace,
		"deviceId":    deviceID,
		"step":        step,
		"done":        done,
	}
	if err != nil {
		event["error"] = err.Error()
	}
	a.Emit(event)
}
