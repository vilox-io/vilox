package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"log/slog"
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
	return o.Authority.StopOwned(ctx, workspace, hold)
}

type RunDeviceReconcileStage string

const (
	RunDeviceReattach RunDeviceReconcileStage = "reattach"
	RunDeviceStop     RunDeviceReconcileStage = "stop"
	RunDeviceJournal  RunDeviceReconcileStage = "journal"
)

// The API maps these internal stages to its public recovery diagnostics. The
// native cause remains available without becoming a public transport message.
type RunDeviceReconcileError struct {
	Stage RunDeviceReconcileStage
	Cause error
}

func (e *RunDeviceReconcileError) Error() string {
	return "RUN_DEVICE_RECONCILE_" + string(e.Stage) + "_FAILED"
}
func (e *RunDeviceReconcileError) Unwrap() error { return e.Cause }

// ReconcileRunDevice consumes the originally captured holder and native
// identity. Cancellation does not first fence the device: the following
// reattach, stop and journal reconciliation share one completion phase with
// final cleanup, and issue only the fence needed for this recovery.
func (o *Orchestrator) ReconcileRunDevice(ctx context.Context, workspace string, expected contracts.Device, hold contracts.Hold) error {
	failure := func(stage RunDeviceReconcileStage, err error) error {
		slog.Warn("run device reconciliation failed", "deviceId", expected.DeviceID, "stage", stage, "error", err)
		return &RunDeviceReconcileError{Stage: stage, Cause: err}
	}
	if hold.OwnerKind != "run" || hold.WorkspaceID != workspace || hold.OwnerID == "" || hold.DeviceID != expected.DeviceID || hold.HoldID == "" || hold.HoldID != expected.HoldID {
		return failure(RunDeviceReattach, errors.New("RUN_DEVICE_OWNER_REQUIRED"))
	}
	if _, err := o.cancelDeviceExecution(ctx, workspace, hold.OwnerID, hold.DeviceID); err != nil {
		return err
	}
	leave, err := o.enterDeviceFinalization(ctx, workspace, hold.OwnerID, hold.DeviceID)
	if err != nil {
		return failure(RunDeviceReattach, err)
	}
	defer leave()
	currentHold, err := o.Authority.Hold(ctx, hold.HoldID, workspace)
	if err != nil {
		return failure(RunDeviceReattach, err)
	}
	current, err := o.Authority.Device(ctx, expected.DeviceID)
	if err != nil {
		return failure(RunDeviceReattach, err)
	}
	if current.HoldID != hold.HoldID || currentHold.HoldID != hold.HoldID || currentHold.DeviceID != hold.DeviceID || currentHold.WorkspaceID != hold.WorkspaceID || currentHold.OwnerID != hold.OwnerID || currentHold.OwnerKind != hold.OwnerKind || currentHold.PrincipalID != hold.PrincipalID || currentHold.Epoch != hold.Epoch || (currentHold.State != "active" && currentHold.State != "offline_hold" && currentHold.State != "needs_attention") {
		return failure(RunDeviceReattach, errors.New("RUN_DEVICE_OWNER_CHANGED"))
	}
	// An earlier admitted stop may change these fields for this same holder.
	// Keep every native identity field from the request: Authority.Reattach
	// validates that original generation before and after its native call.
	expected.Epoch, expected.Fenced, expected.ActiveInputID = current.Epoch, current.Fenced, current.ActiveInputID
	if expected, err = o.Authority.Reattach(ctx, workspace, expected); err != nil {
		return failure(RunDeviceReattach, err)
	}
	if expected, err = o.Authority.Stop(ctx, workspace, expected); err != nil {
		return failure(RunDeviceStop, err)
	}
	run, err := o.Status(ctx, workspace, hold.OwnerID)
	if err != nil {
		return failure(RunDeviceJournal, err)
	}
	if resource := o.finalizeRunDevice(ctx, run, hold.DeviceID, currentHold); resource != nil {
		return failure(RunDeviceJournal, errors.New(resource.Reason))
	}
	currentHold, err = o.Authority.Hold(ctx, hold.HoldID, workspace)
	if err != nil {
		return failure(RunDeviceJournal, err)
	}
	if currentHold.State != "released" {
		return failure(RunDeviceJournal, errors.New("CRITICAL_RESOURCE_UNRESOLVED"))
	}
	return nil
}
