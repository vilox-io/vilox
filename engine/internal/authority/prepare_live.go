package authority

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/occupy"
)

// PrepareDevice runs the platform's declared preparation steps and keeps the
// resulting execution connection in this process.
func (a *Authority) PrepareDevice(ctx context.Context, id string, preparation providers.Preparation) (providers.Prepared, error) {
	return a.prepareDevice(ctx, id, preparation, false)
}

// ReprepareHeld rebuilds a dead runner for a device the caller already write-
// leases — a run batch owning the Execute lease, or a manual operation
// (Studio or agent session) inside its Operate lease. Both hold shapes are
// exclusive writers, so taking the occupancy hold here would self-deadlock
// against the caller's own lease; this path skips exactly the acquisition
// and nothing else: the preparation mutex still fences device-page prepares,
// and every preparation step runs identically.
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
	var registry *providers.AgentRegistry
	var prior *providers.Agent
	if device.Platform == "harmony" {
		registry = nativeRegistry(adapter)
		if registry != nil {
			prior, _ = registry.Get(device)
		}
	}
	prepared, launcherExit, err := providers.Prepare(ctx, adapter, device, preparation, func(step string, done bool, err error) {
		a.emitPreparation(preparation.WorkspaceID, device.DeviceID, step, done, err)
	})
	if registry != nil {
		// Device v0.1.2 probes Harmony after Bind. Only a changed binding
		// proves that a failed prepare replaced the previous connection.
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && launcherExit == nil && registry.Processes != nil {
			launcherExit = registry.Processes.ExitSignal(launcherKey(prepared.Device))
		}
		if err == nil && launcherExit.Closed() {
			err = providers.ErrNativeExecutionStopped
		}
		if err != nil {
			current, _ := registry.Get(device)
			if current != prior {
				// A carrier switch can hide the previous record from LiveDevice.
				// The preparation mutex still protects that exact device here.
				a.mu.Lock()
				previous := a.prepared[id]
				a.mu.Unlock()
				a.InvalidateSession(previous.Device)
				if current != nil {
					device.PreparationID = current.ConfigurationPreparationID
					err = errors.Join(err, releasePrepared(ctx, registry, device))
				}
			}
		}
	}
	if err != nil {
		return providers.Prepared{}, err
	}
	a.mu.Lock()
	a.prepared[id] = preparedSession{Device: prepared.Device, input: preparation, launcherExit: launcherExit}
	a.mu.Unlock()
	return prepared, nil
}

// InstallDeviceCA owns the device for the entire platform-specific install.
// Restarting adbd severs the instrumentation's UiAutomation Binder even when
// the app process still answers hello. Publish a fresh session only on success.
func (a *Authority) InstallDeviceCA(ctx context.Context, deviceID string, install func(context.Context, *contracts.Device) (map[string]any, error)) (map[string]any, error) {
	lock := a.PrepareLock(deviceID)
	lock.Lock()
	defer lock.Unlock()
	release, err := a.holdDeviceExecute(deviceID, "studio")
	if err != nil {
		return nil, err
	}
	defer release()
	latest, err := a.LiveDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if latest.Platform != "android" || latest.Kind != "simulator" || latest.SessionID == "" {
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
	input := a.prepared[deviceID].input
	delete(a.prepared, deviceID)
	a.mu.Unlock()
	result, err := install(ctx, &latest)
	if err != nil {
		return nil, err
	}
	if _, err := a.prepareDeviceLocked(ctx, deviceID, input); err != nil {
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
