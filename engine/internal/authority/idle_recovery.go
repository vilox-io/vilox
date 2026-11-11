package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// Carrier recovery retains the native result journal. Replacing an executor
// is a separate transition: its matching session must explicitly require it,
// and no unresolved input or concurrent UI operation may be retired here.
func (a *Authority) restoreIdleExecutor(ctx context.Context, workspace string, expected contracts.Device) error {
	leave, err := a.nativeTurn(ctx, expected.DeviceID)
	if err != nil {
		return err
	}
	defer leave()
	p := a.providers[expected.Platform]
	status, err := p.SessionStatus(ctx, expected)
	if err != nil {
		return err
	}
	if status.SessionID != expected.SessionID {
		return providers.ErrNativeControlIdentityChanged
	}
	switch status.State {
	case "idle", "running":
		return nil
	case "restart_required":
	default:
		// A normal native Stop is an operator decision, not an automatic
		// restart request. Reconnection must preserve it.
		return providers.ErrNativeExecutionStopped
	}
	lane := a.lane(expected.DeviceID)
	lane.Lock()
	current, err := a.Device(ctx, expected.DeviceID)
	if err == nil && (!sameRecoveryGeneration(expected, current) || current.Fenced || current.ActiveInputID != "" || current.HoldID == "") {
		err = ErrExecutorRestartRequired
	}
	if err == nil {
		var hold contracts.Hold
		hold, err = a.Hold(ctx, current.HoldID, workspace)
		if err == nil && hold.State != "active" {
			err = ErrExecutorRestartRequired
		}
	}
	if err == nil {
		// Closing admission while the native lane is owned prevents an input
		// from starting between the idle check and executor retirement.
		current, err = a.beginStopLocked(ctx, workspace, current)
	}
	lane.Unlock()
	if err != nil {
		return err
	}
	stopped, err := a.finishStop(ctx, workspace, current)
	if errors.Is(err, ErrExecutorRestartRequired) {
		stopped, err = a.restartExecutor(ctx, workspace, stopped)
	}
	if err != nil {
		return err
	}
	_, err = a.resumeExecution(ctx, workspace, stopped)
	return err
}
