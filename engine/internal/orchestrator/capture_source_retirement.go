package orchestrator

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
)

// Source retirement shares the original finalizer's gate. It does not retire
// the business App, release its hold, or change the sealed attempt/report.
func (o *Orchestrator) closeRunCaptureSource(ctx context.Context, principal authz.Principal, workspace, sessionID, requestID string, input contracts.NetworkCaptureSourceTerminationRequest) error {
	var session contracts.NetworkSession
	if _, err := o.Store.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return err
	}
	if session.Owner.Kind != "run" || session.Owner.RunID == "" || session.Handover.ManualOwner.PrincipalID != principal.ID {
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	leave, err := o.enterDeviceFinalization(ctx, workspace, session.Owner.RunID, session.DeviceID)
	if err != nil {
		return err
	}
	defer leave()
	var run contracts.Run
	if _, err = o.Store.GetInWorkspace(ctx, "run", session.Owner.RunID, workspace, &run); err != nil {
		return err
	}
	if run.SealedAt == "" || run.NetworkSessions[session.DeviceID] != sessionID || run.DefinitionHash != session.Owner.DefinitionHash {
		return errors.New("RUN_EXECUTION_NOT_CLOSED")
	}
	if err = o.waitDeviceExecution(ctx, run.RunID, session.DeviceID); err != nil {
		return err
	}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err = o.Store.GetInWorkspace(ctx, "attempt", id, workspace, &attempt); err != nil {
			return err
		}
		if attempt.DeviceID != session.DeviceID {
			continue
		}
		if attempt.RunID != run.RunID {
			return errors.New("RUN_ATTEMPT_OWNER_CHANGED")
		}
		for suffix, kind := range map[string]string{":operations": "attempt_operations", ":worker": "worker_context"} {
			var closure contracts.ResourceClosure
			if _, err = o.Store.GetInWorkspace(ctx, "closure", id+suffix, workspace, &closure); err != nil {
				return err
			}
			if closure.OwnerScope != "attempt" || closure.OwnerID != id || closure.DeviceID != session.DeviceID || closure.Kind != kind || closure.Status != "closed" || closure.ProofRef == "" {
				return errors.New("RUN_EXECUTION_NOT_CLOSED")
			}
		}
	}
	device, err := o.Authority.Device(ctx, session.DeviceID)
	if err != nil {
		return err
	}
	hold, err := o.Authority.Hold(ctx, device.HoldID, workspace)
	if err != nil {
		return err
	}
	if hold.OwnerKind != "run" || hold.OwnerID != run.RunID || hold.DeviceID != session.DeviceID || hold.SessionID != device.SessionID || hold.Epoch != device.Epoch || (hold.State != "active" && hold.State != "needs_attention") {
		return errors.New("RUN_DEVICE_OWNER_CHANGED")
	}
	err = o.Net.CloseRunCaptureSource(ctx, principal, workspace, sessionID, requestID, input, hold, nil)
	var products *netplane.RunCaptureSourceProductsRequired
	if errors.As(err, &products) {
		plan, planErr := o.Authority.PlanCaptureSourceController(ctx, workspace, products.Device, input.ControllerArtifact, input.ControllerTestArtifact)
		if planErr != nil {
			return planErr
		}
		err = o.Net.CloseRunCaptureSource(ctx, principal, workspace, sessionID, requestID, input, hold, &plan)
	}
	var controller *netplane.RunCaptureSourceControllerRequired
	if !errors.As(err, &controller) {
		return err
	}
	if !controller.ResetAdmitted || session.Capture.Facts.Platform != "harmony" {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_UNCONFIRMED")
	}
	device, err = o.Authority.Device(ctx, session.DeviceID)
	if err != nil {
		return err
	}
	original := controller.Device
	if device.DeviceID != original.DeviceID || device.PreparationID != original.PreparationID || device.SessionID != original.SessionID || device.HoldID != original.HoldID || device.Epoch != original.Epoch || device.ConnectionGeneration != original.ConnectionGeneration || device.BootIdentity != original.BootIdentity || device.PlatformIdentityRef != original.PlatformIdentityRef || device.ActiveInputID != original.ActiveInputID || !device.Fenced {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	// The original source is already proved closed. Authority consumes that
	// proof before replacing its execution session; no original input is sent.
	// Do not enter ResetDeviceExecution: this callback already owns its gate.
	if controller.ResumeOnly {
		_, err = o.Authority.ResumeCaptureSourceController(ctx, workspace, device, controller.Preparation)
	} else {
		_, err = o.Authority.ResetCaptureSourceController(ctx, workspace, device, controller.Preparation)
	}
	if err != nil {
		return err
	}
	device, err = o.Authority.Device(ctx, session.DeviceID)
	if err != nil {
		return err
	}
	continued, err := o.Authority.Hold(ctx, hold.HoldID, workspace)
	if err != nil {
		return err
	}
	if continued.OwnerKind != hold.OwnerKind || continued.OwnerID != hold.OwnerID || continued.DeviceID != hold.DeviceID || continued.WorkspaceID != hold.WorkspaceID || continued.PrincipalID != hold.PrincipalID || continued.Epoch != hold.Epoch || continued.SessionID != device.SessionID || device.HoldID != hold.HoldID || (continued.State != "active" && continued.State != "needs_attention") {
		return errors.New("RUN_DEVICE_OWNER_CHANGED")
	}
	return o.Net.CloseRunCaptureSource(ctx, principal, workspace, sessionID, requestID, input, continued, nil)
}
