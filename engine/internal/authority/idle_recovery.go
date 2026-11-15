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
func (a *Authority) restoreIdleExecutor(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
	leave, err := a.nativeTurn(ctx, expected.DeviceID)
	if err != nil {
		return expected, err
	}
	defer leave()
	return a.restoreIdleExecutorOwned(ctx, workspace, expected)
}

// The caller owns the native lane, including the completed identity handoff.
func (a *Authority) restoreIdleExecutorOwned(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
	p := a.providers[expected.Platform]
	status, err := p.SessionStatus(ctx, expected)
	if err != nil {
		return expected, err
	}
	if status.SessionID != expected.SessionID {
		return expected, providers.ErrNativeControlIdentityChanged
	}
	switch status.State {
	case "idle", "running":
		return expected, nil
	case "restart_required":
	default:
		// A normal native Stop is an operator decision, not an automatic
		// restart request. Reconnection must preserve it.
		return expected, providers.ErrNativeExecutionStopped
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
		return current, err
	}
	stopped, err := a.finishStop(ctx, workspace, current)
	if errors.Is(err, ErrExecutorRestartRequired) {
		stopped, err = a.restartExecutor(ctx, workspace, stopped)
	}
	if err != nil {
		return stopped, err
	}
	resumed, err := a.resumeExecution(ctx, workspace, stopped)
	if err != nil {
		return resumed, err
	}
	if resumed.PreparationID != current.PreparationID {
		// current is the actual fenced original returned by beginStopLocked,
		// before restartExecutor replaced it. Verify its resource proof rather
		// than reconstructing a fence on the pre-admission snapshot.
		if _, closed, err := a.closedExecutorSource(ctx, current); err != nil || !closed {
			return resumed, errors.Join(errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED"), err)
		}
	}
	return resumed, nil
}
