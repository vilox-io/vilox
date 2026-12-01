package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// ValidateRunDevice validates a queue candidate without acquiring or renewing
// ownership. Actual execution still acquires the device and confirms control;
// an idle candidate does not need a fresh action-admission control timestamp.
func (a *Authority) ValidateRunDevice(ctx context.Context, workspace, deviceID, runID string) (contracts.Device, error) {
	var device contracts.Device
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return device, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	lock := a.lane(deviceID)
	if err := lock.LockContext(ctx); err != nil {
		return device, err
	}
	defer lock.Unlock()
	var err error
	device, err = a.Device(ctx, deviceID)
	if err != nil {
		return device, err
	}
	prepared, err := a.completedPreparationBinding(ctx, device)
	if err != nil {
		if errors.Is(err, errPreparationMustResolve) {
			return device, &Error{Code: "PREPARATION_REQUIRED", NotAdmitted: true, Settlement: "not_sent", Cause: err}
		}
		return device, err
	}
	if device.Readiness["program"].Status != "ready" {
		return device, errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
	}
	if device.SessionID == "" || device.Control.Status != "connected" || device.Control.SessionID != device.SessionID {
		return device, &Error{Code: "DEVICE_CONTROL_UNAVAILABLE", NotAdmitted: true, Settlement: "not_sent"}
	}
	policy, _, err := a.workspaceSnapshot(ctx, workspace)
	if err != nil {
		return device, err
	}
	if err = a.requirePreparedAppScope(ctx, device, policy); err != nil {
		return device, err
	}
	if device.DeviceID != deviceID || device.PlatformIdentityRef == "" || prepared.CandidateDevice.DeviceID != device.DeviceID {
		return device, &Error{Code: "PREPARATION_REQUIRED", NotAdmitted: true, Settlement: "not_sent"}
	}
	if device.ActiveInputID != "" {
		return device, &Error{Code: "DEVICE_BUSY", InputID: device.ActiveInputID, Settlement: "not_sent", NotAdmitted: true}
	}
	if device.HoldID != "" {
		var own contracts.Hold
		if _, err = a.Store.Get(ctx, "hold", device.HoldID, &own); err != nil {
			return device, err
		}
		if runID == "" || own.WorkspaceID != workspace || own.HoldID != device.HoldID || own.DeviceID != deviceID || own.OwnerKind != "run" || own.OwnerID != runID ||
			own.State != "active" || own.SessionID != device.SessionID {
			return device, errors.New("DEVICE_BUSY")
		}
	}
	return device, nil
}
