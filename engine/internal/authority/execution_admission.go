package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// AdmitRunExecution precedes the lane's first attempt/input. Unlike a pinned
// observation, it may consume the exact executor handoff completed by this
// admission. It never adopts an unrelated current session after a failed probe.
func (a *Authority) AdmitRunExecution(ctx context.Context, workspace, run string, expected contracts.Hold) (contracts.Device, contracts.Hold, error) {
	leave, err := a.nativeTurn(ctx, expected.DeviceID)
	if err != nil {
		return contracts.Device{}, expected, err
	}
	defer leave()
	lane := a.lane(expected.DeviceID)
	if err := lane.LockContext(ctx); err != nil {
		return contracts.Device{}, expected, err
	}
	defer lane.Unlock()
	original, hold, err := a.runExecutionSnapshot(ctx, workspace, run, expected)
	if err == nil && original.SessionID != expected.SessionID {
		err = controlAdmissionChanged()
	}
	if err == nil {
		_, err = a.completedPreparationBinding(ctx, original)
	}
	if err != nil {
		return original, hold, err
	}
	return original, hold, RequireControl(original)
}

// The caller holds the device state lane. SessionID may change only through
// this admission's returned recovery result; the durable Hold follows it.
func (a *Authority) runExecutionSnapshot(ctx context.Context, workspace, run string, expected contracts.Hold) (contracts.Device, contracts.Hold, error) {
	d, err := a.Device(ctx, expected.DeviceID)
	if err != nil {
		return d, expected, err
	}
	h, err := a.Hold(ctx, expected.HoldID, workspace)
	if err != nil {
		return d, h, err
	}
	if expected.WorkspaceID != workspace || expected.OwnerID != run || expected.OwnerKind != "run" || expected.State != "active" ||
		h.HoldID != expected.HoldID || h.WorkspaceID != workspace || h.OwnerID != run || h.OwnerKind != "run" || h.State != "active" ||
		h.DeviceID != expected.DeviceID || d.HoldID != h.HoldID || d.SessionID != h.SessionID {
		return d, h, errors.New("RUN_NATIVE_HOLD_SCOPE_MISMATCH")
	}
	if d.ActiveInputID != "" {
		return d, h, &Error{Code: "INPUT_FENCED", NotAdmitted: true, Settlement: "not_sent"}
	}
	if d.Readiness["program"].Status != "ready" {
		return d, h, errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
	}
	return d, h, nil
}

func controlAdmissionChanged() error {
	return &Error{Code: "DEVICE_CONTROL_CONNECTION_CHANGED", NotAdmitted: true, Settlement: "not_sent"}
}
