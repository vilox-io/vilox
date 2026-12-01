package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"sync"
)

type runDeviceKey struct {
	workspace, run, device string
}

type runDeviceGate struct {
	token chan struct{}
	users int
}

// Stops and final owner release are one ordered completion phase per run and
// device. A gate grants no authority: every native stop still validates its
// captured original hold after admission. Waiters retain the same gate until
// they leave; its last user removes it instead of retaining historical runs.
func (o *Orchestrator) enterDeviceFinalization(ctx context.Context, workspace, run, device string) (func(), error) {
	if workspace == "" || run == "" || device == "" {
		return nil, errors.New("RUN_DEVICE_OWNER_REQUIRED")
	}
	key := runDeviceKey{workspace, run, device}
	o.runMu.Lock()
	if o.deviceGates == nil {
		o.deviceGates = map[runDeviceKey]*runDeviceGate{}
	}
	gate := o.deviceGates[key]
	if gate == nil {
		gate = &runDeviceGate{token: make(chan struct{}, 1)}
		gate.token <- struct{}{}
		o.deviceGates[key] = gate
	}
	gate.users++
	o.runMu.Unlock()
	releaseReference := func() {
		o.runMu.Lock()
		gate.users--
		if gate.users == 0 {
			delete(o.deviceGates, key)
		}
		o.runMu.Unlock()
	}
	select {
	case <-ctx.Done():
		releaseReference()
		return nil, ctx.Err()
	case <-gate.token:
	}
	if err := ctx.Err(); err != nil {
		gate.token <- struct{}{}
		releaseReference()
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			gate.token <- struct{}{}
			releaseReference()
		})
	}, nil
}

// The attempt's hold is captured before waiting. Re-reading the current device
// here would let an old uncertain operation stop a replacement owner.
func (o *Orchestrator) stopOwnedRunHold(ctx context.Context, workspace string, hold contracts.Hold) error {
	if hold.OwnerKind != "run" || hold.WorkspaceID != workspace {
		return errors.New("STOP_OWNER_REQUIRED")
	}
	leave, err := o.enterDeviceFinalization(ctx, workspace, hold.OwnerID, hold.DeviceID)
	if err != nil {
		return err
	}
	defer leave()
	return o.Authority.StopOwned(ctx, workspace, hold)
}

// The caller holds the run/device completion gate. The same owner-bound reset
// serves an interrupted case and independent case continuation.
func (o *Orchestrator) resetOwnedRunDevice(ctx context.Context, run contracts.Run, hold contracts.Hold) (contracts.Device, error) {
	current, err := o.Authority.Device(ctx, hold.DeviceID)
	if err != nil {
		return current, err
	}
	checkOwner := func(d contracts.Device) error {
		actual, err := o.Authority.Hold(ctx, hold.HoldID, run.WorkspaceID)
		if err != nil {
			return err
		}
		if hold.OwnerKind != "run" || hold.OwnerID != run.RunID || hold.WorkspaceID != run.WorkspaceID ||
			actual.OwnerKind != "run" || actual.OwnerID != run.RunID || actual.DeviceID != hold.DeviceID ||
			actual.State != hold.State || actual.State != "active" || actual.Epoch != hold.Epoch || d.Epoch != hold.Epoch ||
			d.HoldID != hold.HoldID || actual.SessionID != d.SessionID {
			return errors.New("RUN_DEVICE_OWNER_CHANGED")
		}
		return ctx.Err()
	}
	if err := checkOwner(current); err != nil {
		return current, err
	}
	fresh, err := o.Authority.ResetExecution(ctx, run.WorkspaceID, current)
	if err != nil {
		return fresh, err
	}
	if err := checkOwner(fresh); err != nil {
		return fresh, err
	}
	if fresh.SessionID == "" || fresh.SessionID == current.SessionID || fresh.Fenced || fresh.ActiveInputID != "" {
		return fresh, errors.New("NATIVE_SESSION_REPLACEMENT_INVALID")
	}
	return fresh, nil
}

// A user-requested reset first joins the current device loop. Automatic case
// recovery and continuation reset from inside that loop under the same gate.
func (o *Orchestrator) ResetDeviceExecution(ctx context.Context, workspace string, expected contracts.Device, hold contracts.Hold) (contracts.Device, error) {
	if hold.OwnerKind != "run" || hold.WorkspaceID != workspace || hold.DeviceID != expected.DeviceID || hold.HoldID != expected.HoldID {
		return expected, errors.New("RUN_DEVICE_OWNER_REQUIRED")
	}
	leave, err := o.enterDeviceFinalization(ctx, workspace, hold.OwnerID, hold.DeviceID)
	if err != nil {
		return expected, err
	}
	defer leave()
	// Native stop runs outside the SDK lane. Accepted author operations finish
	// before admission reopens; the device finalizer waits on this same gate.

	current, err := o.Authority.Device(ctx, expected.DeviceID)
	if err != nil {
		return current, err
	}
	if current.HoldID != hold.HoldID {
		return current, errors.New("RUN_DEVICE_OWNER_CHANGED")
	}
	o.StopDebugDevice(hold.OwnerID, hold.DeviceID)
	o.notifyAssignments(hold.OwnerID)
	o.mu.Lock()
	execution := o.deviceExecutions[hold.OwnerID+"/"+hold.DeviceID]
	o.mu.Unlock()
	if execution != nil {
		execution.cancel()
	}
	if err := o.waitDeviceExecution(ctx, hold.OwnerID, hold.DeviceID); err != nil {
		return current, err
	}
	current, err = o.Authority.Device(ctx, expected.DeviceID)
	if err != nil {
		return current, err
	}
	if current.HoldID != hold.HoldID {
		return current, errors.New("RUN_DEVICE_OWNER_CHANGED")
	}
	return o.Authority.ResetExecution(ctx, workspace, current)
}
