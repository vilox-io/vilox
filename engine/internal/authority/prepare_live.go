package authority

import (
	"context"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/store"
)

// PrepareDevice runs the platform's declared preparation steps and keeps the
// resulting execution connection in this process.
func (a *Authority) PrepareDevice(ctx context.Context, id string, preparation providers.Preparation) (providers.Prepared, error) {
	// The device lock is taken before the occupancy hold, in the same order
	// the run-side verification takes them (check under the lock, never the
	// inverse) — one order everywhere is what keeps the two sides from ever
	// waiting on each other.
	lock := a.PrepareLock(id)
	lock.Lock()
	defer lock.Unlock()
	release, err := a.holdDeviceExecute(id, "studio")
	if err != nil {
		return providers.Prepared{}, err
	}
	defer release()
	device, err := a.LiveDevice(ctx, id)
	if err != nil {
		return providers.Prepared{}, err
	}
	adapter := a.providers[device.Platform]
	record := contracts.PreparationRecord{
		PreparationID:   store.ID("prepare"),
		WorkspaceID:     preparation.WorkspaceID,
		DeviceID:        id,
		Kind:            "native",
		State:           "preparing",
		BaseDevice:      device,
		CandidateDevice: device,
		Bindings:        map[string]any{},
		Parameters:      map[string]any{},
		CreatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
		UpdatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}
	record, err = adapter.PlanPreparation(ctx, record, preparation)
	if err != nil {
		return providers.Prepared{}, err
	}
	directories, _ := adapter.(providers.PreparationDirectories)
	if directories != nil {
		if err := directories.RecordPreparation(id, record.PreparationID); err != nil {
			return providers.Prepared{}, err
		}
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
			record.Bindings[key] = value
		}
	}
	prepared := providers.Prepared{Device: record.CandidateDevice}
	prepared.Device.DeviceID = id
	prepared.Device.PreparationID = record.PreparationID
	if directories != nil {
		directories.CompletePreparation(id, record.PreparationID)
	}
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
