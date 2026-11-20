package authority

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/executiontrace"
)

// ValidateRunDevice validates a queue candidate without acquiring or renewing
// ownership. Actual execution still acquires the device and confirms control;
// an idle candidate does not need a fresh action-admission control timestamp.
func (a *Authority) ValidateRunDevice(ctx context.Context, workspace, deviceID, runID string) (contracts.Device, error) {
	defer executiontrace.Stage(ctx, "authority.run_device_admission")()
	var device contracts.Device
	if a.poisoned.Load() || a.Store.DispatchError() != nil {
		return device, errors.New("STUDIO_DURABILITY_UNAVAILABLE")
	}
	lock := a.lane(deviceID)
	if err := lock.LockContext(ctx); err != nil {
		return device, err
	}
	defer lock.Unlock()
	_, _, err := a.Store.Snapshot(ctx, func(read context.Context) (any, error) {
		var err error
		device, err = a.Device(read, deviceID)
		if err != nil {
			return nil, err
		}
		if device.Fenced {
			return nil, &Error{Code: "INPUT_FENCED", NotAdmitted: true, Settlement: "not_sent"}
		}
		if device.Readiness["program"].Status != "ready" {
			return nil, errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
		}
		if device.SessionID == "" || device.Control.Status != "connected" || device.Control.SessionID != device.SessionID {
			return nil, &Error{Code: "DEVICE_CONTROL_UNAVAILABLE", NotAdmitted: true, Settlement: "not_sent"}
		}
		policy, _, err := a.workspaceSnapshot(read, workspace)
		if err != nil {
			return nil, err
		}
		if err = a.requirePreparedAppScope(read, device, policy); err != nil {
			return nil, err
		}
		prepared, err := a.completedPreparationBinding(read, device)
		if err != nil {
			return nil, err
		}
		if device.DeviceID != deviceID || device.PlatformIdentityRef == "" || device.Epoch == "" || prepared.CandidateDevice.Epoch != device.Epoch {
			return nil, errors.New("PREPARATION_MUST_BE_RESOLVED")
		}
		var own contracts.Hold
		if device.HoldID != "" {
			// The device names the global occupancy. A different workspace owns
			// a busy device, not a caller authorization failure; expose no owner.
			_, err = a.Store.Get(read, "hold", device.HoldID, &own)
			if err != nil {
				return nil, err
			}
			if runID == "" || own.WorkspaceID != workspace || own.HoldID != device.HoldID || own.DeviceID != deviceID || own.OwnerKind != "run" || own.OwnerID != runID ||
				own.State != "active" || own.SessionID != device.SessionID || own.Epoch != device.Epoch {
				return nil, errors.New("DEVICE_BUSY")
			}
		}
		if err = a.runDeviceOwnersClear(read, workspace, device, own); err != nil {
			return nil, err
		}
		return nil, nil
	})
	return device, err
}

func (a *Authority) runDeviceOwnersClear(ctx context.Context, workspace string, device contracts.Device, own contracts.Hold) error {
	holds, err := a.Store.List(ctx, "hold", "")
	if err != nil {
		return err
	}
	owners := []string{}
	seen := map[string]bool{}
	for _, raw := range holds {
		var hold contracts.Hold
		if err = contracts.DecodeJSON(raw, &hold); err != nil {
			return err
		}
		if hold.DeviceID != device.DeviceID {
			continue
		}
		if hold.State != "released" && hold.HoldID != own.HoldID {
			return errors.New("DEVICE_BUSY")
		}
		if !seen[hold.OwnerID] {
			seen[hold.OwnerID] = true
			owners = append(owners, hold.OwnerID)
		}
	}
	activeKnown := device.ActiveInputID == ""
	if len(owners) != 0 {
		readInputs := executiontrace.Stage(ctx, "authority.run_device_admission.read_unsettled_inputs")
		inputs, err := a.Store.AdmissionInputs(ctx, device.DeviceID, owners...)
		readInputs()
		if err != nil {
			return err
		}
		for _, raw := range inputs {
			var input contracts.NativeInput
			if err = contracts.DecodeJSON(raw, &input); err != nil {
				return err
			}
			if input.DeviceID != device.DeviceID {
				continue
			}
			// Queueing another cell neither replays nor interrupts this known
			// in-flight input. Unknown history needs the normal release proof.
			if own.HoldID != "" && input.InputID == device.ActiveInputID && input.HoldID == own.HoldID && input.OwnerID == own.OwnerID &&
				input.SessionID == device.SessionID && input.Epoch == device.Epoch && pending(input) {
				activeKnown = true
				continue
			}
			if !a.releaseResolved(ctx, input) {
				return &Error{Code: "NATIVE_EXECUTION_INTERRUPTED", InputID: input.InputID, Settlement: input.Settlement, NotAdmitted: true}
			}
		}
	}
	if !activeKnown {
		return &Error{Code: "DEVICE_BUSY", InputID: device.ActiveInputID, Settlement: "not_sent", NotAdmitted: true}
	}
	historical := []string{}
	for _, owner := range owners {
		if own.HoldID != "" && owner == own.OwnerID {
			if err = a.runDeviceOwnResourcesClear(ctx, workspace, device, own); err != nil {
				return err
			}
			continue
		}
		historical = append(historical, owner)
	}
	if len(historical) == 0 {
		return nil
	}
	readResources := executiontrace.Stage(ctx, "authority.run_device_admission.read_unclosed_resources")
	resources, err := a.Store.AdmissionClosures(ctx, historical...)
	readResources()
	if err != nil {
		return err
	}
	for _, resource := range resources {
		var closure contracts.ResourceClosure
		if err := contracts.DecodeJSON(resource.Body, &closure); err != nil {
			return err
		}
		if closure.Kind == "device_hold" {
			continue
		}
		closureDevice := closure.DeviceID
		if closureDevice == "" {
			closureDevice = resource.OwnerDevice
		}
		if closureDevice != "" && closureDevice != device.DeviceID {
			continue
		}
		if !closure.Critical || closure.Status == "closed" || closure.Status == "superseded" && closure.ProofRef != "" {
			continue
		}
		// The foreground hold and unsettled inputs were checked above. The
		// remaining iPhone Agent-control preparation owns network admission,
		// independently of the Runner that executes this UI lane.
		if device.Platform == "ios" && device.Kind == "physical" && closure.DeviceID == device.DeviceID &&
			closure.OwnerScope == "studio" && closure.OwnerID == resource.RootOwner &&
			(closure.Kind == "ios_agent_control" || closure.Kind == "private_material") {
			var preparation contracts.PreparationRecord
			if _, err := a.Store.Get(ctx, "preparation", closure.OwnerID, &preparation); err != nil {
				return err
			}
			if preparation.Kind == "agent_control" && preparation.DeviceID == device.DeviceID {
				continue
			}
		}
		return errors.New("CRITICAL_RESOURCE_UNRESOLVED")
	}
	return nil
}

// Only execution owners linked by this device's holds are relevant here.
// Independent manual capture is admitted and borrowed by its network owner.
func (a *Authority) runDeviceOwnResourcesClear(ctx context.Context, workspace string, device contracts.Device, own contracts.Hold) error {
	var run contracts.Run
	if _, err := a.Store.GetInWorkspace(ctx, "run", own.OwnerID, workspace, &run); err != nil {
		return err
	}
	// A claimed lane can acquire its hold before the scheduler publishes running.
	if run.RunID != own.OwnerID || run.WorkspaceID != workspace || !containsString(run.DeviceIDs, device.DeviceID) ||
		run.SealedAt != "" || run.CancelRequested || containsString(run.CancelledDeviceIDs, device.DeviceID) ||
		(run.Lifecycle != "queued" && run.Lifecycle != "running" && run.Lifecycle != "waiting_for_devices") {
		return errors.New("OWNER_DEVICE_MISMATCH")
	}
	owners := []string{own.OwnerID}
	pendingAttempts := map[string]bool{}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := a.Store.GetInWorkspace(ctx, "attempt", id, workspace, &attempt); err != nil {
			return err
		}
		if attempt.AttemptID != id || attempt.RunID != own.OwnerID {
			return errors.New("OWNER_DEVICE_MISMATCH")
		}
		if attempt.DeviceID == device.DeviceID {
			owners = append(owners, id)
			pendingAttempts[id] = attempt.HoldID == own.HoldID && attempt.Lifecycle == "running" && attempt.SealedAt == ""
		}
	}
	resources, err := a.Store.ListOwned(ctx, "closure", workspace, owners...)
	if err != nil {
		return err
	}
	for _, raw := range resources {
		var resource contracts.ResourceClosure
		if err = contracts.DecodeJSON(raw, &resource); err != nil {
			return err
		}
		if !resource.Critical || resource.DeviceID != "" && resource.DeviceID != device.DeviceID {
			continue
		}
		if resource.Status == "closed" || resource.Status == "superseded" && resource.ProofRef != "" {
			continue
		}
		if resource.Status == "pending" && (resource.OwnerScope == "run" && resource.OwnerID == own.OwnerID ||
			resource.OwnerScope == "attempt" && pendingAttempts[resource.OwnerID]) {
			continue
		}
		return errors.New("CRITICAL_RESOURCE_UNRESOLVED")
	}
	return nil
}
