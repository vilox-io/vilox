package authority

import (
	"context"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
)

// RunDeviceExecutionClosed checks the receipt for this exact hold, not the
// terminal state of its run or of any other device lane.
func (a *Authority) RunDeviceExecutionClosed(ctx context.Context, hold contracts.Hold) (bool, error) {
	expected := lifecycle.DeviceExecutionResource(hold)
	var actual contracts.ResourceClosure
	if _, err := a.Store.GetInWorkspace(ctx, "closure", expected.ResourceID, hold.WorkspaceID, &actual); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if actual.ResourceID != expected.ResourceID || actual.Kind != expected.Kind || actual.OwnerScope != expected.OwnerScope ||
		actual.OwnerID != expected.OwnerID || actual.DeviceID != expected.DeviceID {
		return false, errors.New("RUN_EXECUTION_CLOSURE_OWNER_CHANGED")
	}
	return actual.Status == "closed" && actual.ProofRef != "", nil
}

// A failed replacement owns its preparation resources even when it never
// published an executor. Its claim, not a missing CandidateDevice, identifies
// which resources the sealed run may retire. The unadmitted record must still
// be the exact fenced owner on this device and generation, with no active
// input and no started native session. Android/Harmony use the same boundary:
// a replacement that stopped before its transport/runner steps has no runner
// available to acknowledge a normal session close.
func unadmittedExecutor(r contracts.PreparationRecord, d contracts.Device) bool {
	if r.Kind != "executor" || !r.KeepFenced || r.CandidateDevice.SessionID != "" || d.SessionID == "" ||
		d.ActiveInputID != "" || !preparationOwns(r, d) ||
		!sameNativeBindingIdentity(r.BaseDevice, d) || r.BaseDevice.BootIdentity != d.BootIdentity ||
		r.BaseDevice.ConnectionGeneration != d.ConnectionGeneration {
		return false
	}
	for _, step := range r.Steps {
		if step.Kind == "native_session" {
			return step.State == "planned" && step.StartedAt == ""
		}
	}
	return false
}

func unadmittedIOSExecutor(r contracts.PreparationRecord, d contracts.Device) bool {
	return d.Platform == "ios" && d.Kind == "physical" && unadmittedExecutor(r, d)
}

// ContinueRunPreparationClose retires this device lane's original executor
// after its execution closure is durable. Android and Harmony continue an
// existing preparation close. A sealed iOS run can also retire its fenced
// Runner when preparation closure never began. For Android and Harmony, the
// caller may establish that this run's capture and bindings have already been
// closed. This never opens a session or changes an original input outcome.
func (a *Authority) ContinueRunPreparationClose(ctx context.Context, workspace, runID string, expected contracts.Hold, observed contracts.Device, networkRetired bool) error {
	lane := a.lane(observed.DeviceID)
	if err := lane.LockContext(ctx); err != nil {
		return err
	}
	unadmitted := false
	id, eligible, err := func() (string, bool, error) {
		current, err := a.Device(ctx, observed.DeviceID)
		if err != nil {
			return "", false, err
		}
		hold, err := a.Hold(ctx, expected.HoldID, workspace)
		if err != nil {
			return "", false, err
		}
		if !sameControlIdentity(current, observed) || !sameNativeBindingIdentity(current, observed) ||
			current.Platform != "android" && current.Platform != "harmony" && current.Platform != "ios" ||
			!current.Fenced || current.BootIdentity == "" || current.BootIdentity != observed.BootIdentity || current.ConnectionGeneration != observed.ConnectionGeneration ||
			expected.OwnerKind != "run" || expected.OwnerID != runID || expected.WorkspaceID != workspace ||
			hold.HoldID != expected.HoldID || hold.OwnerKind != expected.OwnerKind || hold.OwnerID != expected.OwnerID || hold.DeviceID != expected.DeviceID ||
			hold.Epoch != expected.Epoch || hold.PrincipalID != expected.PrincipalID || hold.SessionID != expected.SessionID ||
			current.DeviceID != hold.DeviceID || current.HoldID != hold.HoldID || current.Epoch != hold.Epoch ||
			(hold.State != "active" && hold.State != "needs_attention" && hold.State != "offline_hold") {
			return "", false, errors.New("NATIVE_EXECUTOR_SOURCE_OWNER_CHANGED")
		}
		if current.SessionID != hold.SessionID {
			// Both endpoints may already be retired. Never issue a preparation
			// operation across the generation mismatch.
			return "", false, a.closedRunExecutorReplacement(ctx, current, hold)
		}
		var preparation contracts.PreparationRecord
		if _, err := a.Store.Get(ctx, "preparation", current.PreparationID, &preparation); err != nil {
			return "", false, err
		}
		unadmitted = unadmittedExecutor(preparation, current)
		candidate := preparation.CandidateDevice
		if unadmitted {
			candidate = preparation.BaseDevice
		}
		if preparation.PreparationID != current.PreparationID || preparation.DeviceID != current.DeviceID ||
			candidate.PreparationID != preparation.PreparationID || !sameNativeBindingIdentity(candidate, current) ||
			candidate.ConnectionGeneration != current.ConnectionGeneration {
			return "", false, errors.New("NATIVE_PREPARATION_CHANGED")
		}
		if candidate.BootIdentity != current.BootIdentity {
			// A different kernel uses the existing boot-retirement path, not
			// continuation of this same-boot preparation close.
			return preparation.PreparationID, false, nil
		}
		ios := current.Platform == "ios"
		startClose := ios || (current.Platform == "android" || current.Platform == "harmony") && networkRetired && current.ActiveInputID == ""
		if preparation.State != "closing" && preparation.State != "needs_attention" && !(startClose && preparation.State == "completed") {
			return preparation.PreparationID, false, nil
		}
		if preparation.WorkspaceID != workspace {
			return "", false, errors.New("NATIVE_EXECUTOR_SOURCE_OWNER_CHANGED")
		}
		transportClosed, launcherClosed, processClosed, processCloseUnconfirmed := false, false, false, false
		for _, resource := range preparation.Resources {
			var original contracts.ResourceClosure
			if _, err := a.Store.GetInWorkspace(ctx, "closure", resource.ResourceID, workspace, &original); err != nil {
				return "", false, err
			}
			if resource.OwnerID != preparation.PreparationID || resource.DeviceID != current.DeviceID || !reflect.DeepEqual(original, resource) {
				return "", false, errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
			}
			switch resource.Kind {
			case "native_transport":
				transportClosed = resource.Status == "closed" && resource.ProofRef != ""
			case "native_launcher":
				launcherClosed = resource.Status == "closed" && resource.ProofRef != ""
			case "android_native_process", "harmony_native_process":
				processClosed = resource.Status == "closed" && resource.ProofRef != ""
				processCloseUnconfirmed = resource.Status == "unresolved" && resource.Reason == "closure_unconfirmed"
			}
		}
		// Reverse-order cleanup can stop at the native process before reaching
		// the launcher. A recorded close failure already proves that retirement
		// began; requiring the later launcher receipt makes it impossible to
		// resume. Host-only shutdown without such a receipt is not enough.
		if !startClose && preparation.State != "closing" && !(transportClosed && (processCloseUnconfirmed || processClosed && launcherClosed)) {
			return preparation.PreparationID, false, nil
		}
		var run contracts.Run
		if _, err := a.Store.GetInWorkspace(ctx, "run", runID, workspace, &run); err != nil {
			return "", false, err
		}
		if run.RunID != runID || run.WorkspaceID != workspace || !containsString(run.DeviceIDs, current.DeviceID) ||
			startClose && (run.SealedAt == "" || current.Control.Status == "connected") {
			return "", false, errors.New("RUN_EXECUTION_NOT_CLOSED")
		}
		executionClosed, err := a.RunDeviceExecutionClosed(ctx, hold)
		if err != nil {
			return "", false, err
		}
		if !executionClosed {
			return "", false, errors.New("RUN_EXECUTION_NOT_CLOSED")
		}
		if current.ActiveInputID != "" {
			var input contracts.NativeInput
			if _, err := a.Store.GetInWorkspace(ctx, "input", current.ActiveInputID, workspace, &input); err != nil {
				return "", false, err
			}
			if input.InputID != current.ActiveInputID || input.HoldID != hold.HoldID || input.OwnerID != runID || input.DeviceID != current.DeviceID ||
				input.SessionID != current.SessionID || input.Epoch != current.Epoch || pending(input) {
				return "", false, errors.New("NATIVE_INPUT_UNSETTLED")
			}
		}
		return preparation.PreparationID, true, nil
	}()
	lane.Unlock()
	if err != nil || !eligible {
		return err
	}
	if observed.Platform == "ios" && !unadmitted || observed.Platform == "android" && networkRetired {
		// Record closure of the original native session before returning proof
		// to the run finalizer.
		_, err = a.retireExecutorSource(ctx, workspace, observed)
		return err
	}
	// closePreparation reserves the original lifecycle, rechecks its fenced
	// holder/current preparation under the state lane, and persists each real
	// provider closure using its existing revision checks. Retain its identity
	// for StopOwned's existing closed-source proof path and final release.
	closed, err := a.closePreparation(ctx, workspace, id, preparationClosure{holdID: expected.HoldID, retainBinding: true}, map[string]bool{}, nil)
	if err == nil && closed.State != "resources_closed" {
		err = errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
	}
	return err
}

// An executor replacement can leave the run fenced with both connections
// retired. The immutable preparation must link the exact held session to
// the published one, and the two closures must stand on their own. This proof
// permits cleanup only. Neither session is admitted for execution.
func (a *Authority) closedRunExecutorReplacement(ctx context.Context, current contracts.Device, hold contracts.Hold) error {
	if hold.SessionID == "" || current.SessionID == "" || current.ActiveInputID != "" || current.Control.Status == "connected" {
		return errors.New("NATIVE_EXECUTOR_SOURCE_OWNER_CHANGED")
	}
	source, closed, err := a.closedExecutorSource(ctx, current)
	if err != nil || !closed {
		return errors.Join(errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED"), err)
	}
	base, candidate := source.BaseDevice, source.CandidateDevice
	if source.Kind != "executor" || source.WorkspaceID != hold.WorkspaceID ||
		base.DeviceID != current.DeviceID || base.PlatformIdentityRef != current.PlatformIdentityRef ||
		base.Platform != current.Platform || base.Kind != current.Kind || base.ConnectionGeneration == "" ||
		base.PreparationID != source.PreparationID || base.HoldID != hold.HoldID || base.SessionID != hold.SessionID ||
		base.Epoch != hold.Epoch || current.BootIdentity == "" || base.BootIdentity != current.BootIdentity ||
		candidate.HoldID != hold.HoldID || candidate.Epoch != hold.Epoch || candidate.BootIdentity != current.BootIdentity ||
		candidate.ConnectionGeneration == "" || candidate.ConnectionGeneration != current.ConnectionGeneration {
		return errors.New("NATIVE_EXECUTOR_SOURCE_OWNER_CHANGED")
	}
	executionClosed, err := a.RunDeviceExecutionClosed(ctx, hold)
	if err != nil || !executionClosed {
		return errors.Join(errors.New("RUN_EXECUTION_NOT_CLOSED"), err)
	}
	for _, sessionID := range []string{hold.SessionID, current.SessionID} {
		var resource contracts.ResourceClosure
		_, err := a.Store.GetInWorkspace(ctx, "closure", sessionResourceID(current.DeviceID, sessionID), hold.WorkspaceID, &resource)
		ownerMatches := resource.OwnerScope == "device" && resource.OwnerID == current.DeviceID ||
			resource.OwnerScope == hold.OwnerKind && resource.OwnerID == hold.OwnerID
		if err != nil || !nativeSessionClosed(resource, current.DeviceID, sessionID) || !ownerMatches {
			return errors.Join(errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED"), err)
		}
	}
	return nil
}
