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
	original, hold, err := a.runExecutionSnapshot(ctx, workspace, run, expected)
	if err == nil && original.SessionID != expected.SessionID {
		err = controlAdmissionChanged()
	}
	if err == nil {
		_, err = a.completedPreparationBinding(ctx, original)
	}
	if err == nil {
		err = a.runExecutionInputsClear(ctx, workspace, original)
	}
	lane.Unlock()
	if err != nil {
		return original, hold, err
	}

	selected := original
	var probe controlProbeResult
	if err = RequireControl(original); err != nil {
		var probeErr error
		restore := func(ctx context.Context, workspace string, attached contracts.Device) (contracts.Device, error) {
			if !sameRecoveryGeneration(original, attached) || original.Epoch != attached.Epoch || original.BootIdentity != attached.BootIdentity {
				return attached, controlAdmissionChanged()
			}
			return a.restoreIdleExecutorOwned(ctx, workspace, attached)
		}
		probe, probeErr = a.probeControlWithRecovery(ctx, original, true, restore)
		if probeErr != nil {
			return original, hold, probeErr
		}
		if probe.recovered != nil {
			selected = *probe.recovered
		}
	}
	if err := lane.LockContext(ctx); err != nil {
		return selected, hold, err
	}
	defer lane.Unlock()
	current, hold, err := a.runExecutionSnapshot(ctx, workspace, run, expected)
	if err != nil {
		return current, hold, err
	}
	if !sameControlConnection(selected, current) || selected.HoldID != current.HoldID || selected.Epoch != current.Epoch ||
		original.PlatformIdentityRef != current.PlatformIdentityRef || original.Platform != current.Platform || original.Kind != current.Kind ||
		original.BootIdentity != current.BootIdentity {
		return current, hold, controlAdmissionChanged()
	}
	if !sameControlConnection(original, selected) {
		// Only a completed recovery result can select another session. Its
		// original native source must already have a durable terminal proof.
		if original.BootIdentity == "" || original.PlatformIdentityRef == "" {
			return current, hold, controlAdmissionChanged()
		}
		closed, readErr := a.nativeSessionClosure(ctx, original)
		if readErr != nil {
			return current, hold, readErr
		}
		if !nativeSessionClosed(closed, original.DeviceID, original.SessionID) {
			return current, hold, errors.New("NATIVE_SESSION_NOT_DRAINED")
		}
	}
	if _, err = a.completedPreparationBinding(ctx, current); err == nil {
		err = a.runExecutionInputsClear(ctx, workspace, current)
	}
	if err == nil {
		err = RequireControl(current)
		var unavailable *Error
		if current.Control == probe.control && errors.As(err, &unavailable) {
			unavailable.Cause = probe.cause
		}
	}
	return current, hold, err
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
		h.DeviceID != expected.DeviceID || h.Epoch != expected.Epoch || d.HoldID != h.HoldID || d.Epoch != h.Epoch || d.SessionID != h.SessionID {
		return d, h, errors.New("RUN_NATIVE_HOLD_SCOPE_MISMATCH")
	}
	if d.Fenced || d.ActiveInputID != "" {
		return d, h, &Error{Code: "INPUT_FENCED", NotAdmitted: true, Settlement: "not_sent"}
	}
	if d.Readiness["program"].Status != "ready" {
		return d, h, errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
	}
	return d, h, nil
}

func (a *Authority) runExecutionInputsClear(ctx context.Context, workspace string, d contracts.Device) error {
	unresolved, err := a.sdkSessionUnresolved(ctx, workspace, d)
	if err != nil {
		return err
	}
	if unresolved {
		return errors.New("APP_SDK_UNCONFIRMED")
	}
	return nil
}

func controlAdmissionChanged() error {
	return &Error{Code: "DEVICE_CONTROL_CONNECTION_CHANGED", NotAdmitted: true, Settlement: "not_sent"}
}
