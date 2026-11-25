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
	endpoints, err := o.Net.RunEndpoints(ctx, workspace, hold.OwnerID, hold.DeviceID)
	if err != nil {
		return err
	}
	for _, endpoint := range endpoints {
		if endpoint.Delivered && endpoint.RetirementStatus != "reclaimable" {
			return o.Authority.StopCancelledNetworkOwner(ctx, workspace, hold)
		}
	}
	sources, err := o.Net.RunSourceClients(ctx, workspace, hold.OwnerID, hold.DeviceID)
	if err != nil {
		return err
	}
	for _, source := range sources {
		if source.RetirementStatus != "reclaimable" {
			return o.Authority.StopCancelledNetworkOwner(ctx, workspace, hold)
		}
	}
	return o.Authority.StopOwned(ctx, workspace, hold)
}

// The caller holds the run/device completion gate. The same owner-bound reset
// serves case recovery, independent case continuation and final owner cleanup.
// Authority alone proves retirement of the original native/SDK generation.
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
			actual.State != hold.State || (actual.State != "active" && actual.State != "needs_attention") || actual.Epoch != hold.Epoch || d.Epoch != hold.Epoch ||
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
	// Stop the old lane, leaving unstarted work assigned to this device. An
	// obsolete recovery request cannot stop a new lane behind this gate.
	if _, err := o.stopDeviceExecution(ctx, workspace, hold.OwnerID, hold.DeviceID, "stop_device_for_recovery"); err != nil {
		return current, err
	}
	if current.Fenced && current.PreparationID != "" && (current.Platform == "android" || current.Platform == "harmony") {
		// A prior reset may have closed the control transport before it could
		// retire the remote executor. Finish that same close under this device's
		// completion gate so Drain can use its proof instead of requiring a reply
		// from a retired transport. The run may still have pending cases.
		if err = o.Authority.ContinueRunPreparationClose(ctx, workspace, hold.OwnerID, hold, current, false); err != nil {
			return current, err
		}
	}
	stopped, err := o.Authority.DrainExecution(ctx, workspace, current)
	if err != nil {
		return stopped, err
	}
	if err := o.waitDeviceExecution(ctx, hold.OwnerID, hold.DeviceID); err != nil {
		return stopped, err
	}
	current, err = o.Authority.Device(ctx, expected.DeviceID)
	if err != nil {
		return current, err
	}
	if current.HoldID != hold.HoldID {
		return current, errors.New("RUN_DEVICE_OWNER_CHANGED")
	}
	// Finalization owns the choice between reopening a stopped source and
	// releasing a proven retired source. Do not rebuild a retired executor
	// from historical artifacts just to release this run's hold.
	run, err := o.Status(ctx, workspace, hold.OwnerID)
	if err != nil {
		return current, err
	}
	if resource := o.finalizeRunDevice(ctx, run, hold.DeviceID, hold); resource != nil {
		return current, errors.New(resource.Reason)
	}
	released, err := o.Authority.Hold(ctx, hold.HoldID, workspace)
	if err != nil {
		return current, err
	}
	if released.State != "released" {
		return current, errors.New("RUN_DEVICE_RESOURCES_UNRESOLVED")
	}
	return o.Authority.Device(ctx, hold.DeviceID)
}
