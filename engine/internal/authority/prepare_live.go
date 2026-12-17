package authority

import (
	"context"
	"errors"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/occupy"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/store"
)

// PrepareDevice runs the platform's declared preparation steps and keeps the
// resulting execution connection in this process.
func (a *Authority) PrepareDevice(ctx context.Context, id string, preparation providers.Preparation) (providers.Prepared, error) {
	return a.prepareDevice(ctx, id, preparation, false)
}

// ReprepareHeld rebuilds a dead runner for a device the caller already write-
// leases — a run whose batch owns the device. Taking the occupancy hold here
// would self-deadlock against that lease, so this path skips exactly the
// acquisition and nothing else: the preparation mutex still fences device-
// page prepares, and every preparation step runs identically. iOS physical
// runners are the only carriers proven to die mid-hold; other platforms keep
// their honest failure until evidence says otherwise.
func (a *Authority) ReprepareHeld(ctx context.Context, device contracts.Device) (contracts.Device, error) {
	if !providers.SupportsRunnerRecovery(device) {
		return contracts.Device{}, errors.New("RUNNER_RECOVERY_UNSUPPORTED")
	}
	workspace, ok := a.preparationWorkspace(device.DeviceID)
	if !ok {
		return contracts.Device{}, errors.New("DEVICE_PREPARATION_ORIGIN_UNKNOWN")
	}
	prepared, err := a.prepareDevice(ctx, device.DeviceID, providers.Preparation{WorkspaceID: workspace}, true)
	if err != nil {
		return contracts.Device{}, err
	}
	return prepared.Device, nil
}

// ReprepareDevice rebuilds a dead runner for an idle device, taking the full
// preparation occupancy itself. It backs registry-driven recovery outside a
// run: device-page observation, capture verification, diagnostics.
// A device already write-leased by a run or a manual operation is not idle:
// the acquisition refuses with DEVICE_BUSY, and that refusal is never the
// failure of the call that led to the recovery.
func (a *Authority) ReprepareDevice(ctx context.Context, deviceID string) (contracts.Device, error) {
	// Idle-device rebuild starts no discovery or planning while the device is
	// write-leased: a run batch or a manual operation owns that lease, and
	// the caller keeps the transport failure that led here instead of a busy
	// refusal from this recovery.
	if a.occupancy.Owner(deviceID) != "" {
		return contracts.Device{}, occupy.ErrBusy
	}
	device, err := a.LiveDevice(ctx, deviceID)
	if err != nil {
		return contracts.Device{}, err
	}
	if !providers.SupportsRunnerRecovery(device) {
		return contracts.Device{}, errors.New("RUNNER_RECOVERY_UNSUPPORTED")
	}
	workspace, ok := a.preparationWorkspace(deviceID)
	if !ok {
		return contracts.Device{}, errors.New("DEVICE_PREPARATION_ORIGIN_UNKNOWN")
	}
	prepared, err := a.prepareDevice(ctx, deviceID, providers.Preparation{WorkspaceID: workspace}, false)
	if err != nil {
		return contracts.Device{}, err
	}
	return prepared.Device, nil
}

func (a *Authority) prepareDevice(ctx context.Context, id string, preparation providers.Preparation, held bool) (providers.Prepared, error) {
	// The device lock is taken before the occupancy hold, in the same order
	// the run-side verification takes them (check under the lock, never the
	// inverse) — one order everywhere is what keeps the two sides from ever
	// waiting on each other.
	lock := a.PrepareLock(id)
	lock.Lock()
	defer lock.Unlock()
	if !held {
		release, err := a.holdDeviceExecute(id, "studio")
		if err != nil {
			return providers.Prepared{}, err
		}
		defer release()
	}
	return a.prepareDeviceLocked(ctx, id, preparation)
}

// The caller holds the device's preparation lock and write lease.
func (a *Authority) prepareDeviceLocked(ctx context.Context, id string, preparation providers.Preparation) (providers.Prepared, error) {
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
	var launcherExit providers.LauncherExit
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
			launcherExit = result.LauncherExit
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
	a.mu.Lock()
	a.prepared[id] = preparedSession{Device: prepared.Device, input: preparation, launcherExit: launcherExit}
	a.mu.Unlock()
	return prepared, nil
}

// InstallDeviceCA serializes the emulator's adb root with preparation and runs.
// Restarting adbd severs the instrumentation's UiAutomation Binder even when
// the app process still answers hello. Publish a fresh session only on success.
func (a *Authority) InstallDeviceCA(ctx context.Context, device contracts.Device, install func(context.Context, *contracts.Device) (map[string]any, error)) (map[string]any, error) {
	if device.Platform != "android" || device.Kind != "simulator" {
		return install(ctx, &device)
	}
	lock := a.PrepareLock(device.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	release, err := a.holdDeviceExecute(device.DeviceID, "studio")
	if err != nil {
		return nil, err
	}
	defer release()
	latest, err := a.LiveDevice(ctx, device.DeviceID)
	if err != nil {
		return nil, err
	}
	if latest.SessionID == "" {
		return install(ctx, &latest)
	}
	probe, ok := a.providers[latest.Platform].(interface {
		DeviceCARequiresADBRestart(context.Context, contracts.Device) (bool, error)
	})
	if !ok {
		return nil, errors.New("ANDROID_CA_RESTART_PROBE_UNAVAILABLE")
	}
	restart, err := probe.DeviceCARequiresADBRestart(ctx, latest)
	if err != nil {
		return nil, err
	}
	if !restart {
		return install(ctx, &latest)
	}
	a.mu.Lock()
	input := a.prepared[device.DeviceID].input
	delete(a.prepared, device.DeviceID)
	a.mu.Unlock()
	result, err := install(ctx, &latest)
	if err != nil {
		return nil, err
	}
	if _, err := a.prepareDeviceLocked(ctx, device.DeviceID, input); err != nil {
		return nil, err
	}
	return result, nil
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
