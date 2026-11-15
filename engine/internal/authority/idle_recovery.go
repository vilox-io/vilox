package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// Carrier recovery retains the native result journal. Replacing an executor
// is a separate transition: its matching session must explicitly require it,
// and no unresolved input, run owner, live capture or concurrent UI operation
// may be retired here. restart_required itself fences the device, so a fence
// does not forbid replacement; the facts in executorSessionIdle do.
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
	if err == nil && (!sameRecoveryGeneration(expected, current) || current.ActiveInputID != "" || current.HoldID == "") {
		err = ErrExecutorRestartRequired
	}
	if err == nil {
		var hold contracts.Hold
		hold, err = a.Hold(ctx, current.HoldID, workspace)
		// A run or management owner reconciles its own fence and resets
		// through its own protocol.
		if err == nil && (hold.State != "active" || current.Fenced && hold.OwnerKind != "manual") {
			err = ErrExecutorRestartRequired
		}
	}
	if err == nil {
		var idle bool
		idle, err = a.executorSessionIdle(ctx, workspace, current)
		if err == nil && !idle {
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

// The session is idle when every input it ran is settled or proven released,
// and no capture source on this device is still active. Closing the executor
// would otherwise retire an unknown input's evidence or a live capture source.
func (a *Authority) executorSessionIdle(ctx context.Context, workspace string, d contracts.Device) (bool, error) {
	rows, err := a.Store.SessionInputs(ctx, workspace, d.DeviceID, d.SessionID)
	if err != nil {
		return false, err
	}
	for _, raw := range rows {
		var input contracts.NativeInput
		if err := contracts.DecodeJSON(raw, &input); err != nil {
			return false, err
		}
		if !a.releaseResolved(ctx, input) {
			return false, nil
		}
	}
	sources, err := a.Store.ActiveNetworkBindingSources(ctx, workspace)
	if err != nil {
		return false, err
	}
	for _, source := range sources {
		if source.DeviceID == d.DeviceID {
			return false, nil
		}
	}
	return true, nil
}
