package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// ValidateSessionSelection binds an existing Session to its workspace and
// device before run admission. Transport and carrier checks remain live reads.
func (n *Netplane) ValidateSessionSelection(ctx context.Context, workspace, sessionID, device string) error {
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errors.New("NETWORK_SESSION_SELECTION_INVALID")
		}
		return err
	}
	if session.SessionID != sessionID || session.DeviceID != device || device == "" {
		return errors.New("NETWORK_SESSION_SELECTION_INVALID")
	}
	lifecycle, _, _, err := n.NetworkTestLifecycle(ctx, session)
	if err != nil {
		return err
	}
	return lifecycle.AdmissionError()
}

type RunCaptureSourceProductsRequired struct{ Device contracts.Device }

func (*RunCaptureSourceProductsRequired) Error() string {
	return "NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_REQUIRED"
}

type RunCaptureSourceControllerRequired struct {
	Preparation   contracts.PreparationRecord
	Device        contracts.Device
	ResetAdmitted bool
	ResumeOnly    bool
}

func (*RunCaptureSourceControllerRequired) Error() string {
	return "NETWORK_CAPTURE_SOURCE_CONTROLLER_REQUIRED"
}

// CloseRunCaptureSource closes the actual source and its run-owned routes. The
// operation is idempotent; controller artifacts are accepted only for Harmony.
func (n *Netplane) CloseRunCaptureSource(ctx context.Context, p authz.Principal, workspace, sessionID, requestID string, input contracts.NetworkCaptureSourceTerminationRequest, hold contracts.Hold, controllerPlan *contracts.PreparationRecord) error {
	if err := p.Require("network.manual", workspace, true); err != nil {
		return err
	}
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return err
	}
	if requestID == "" || hold.HoldID == "" || hold.WorkspaceID != workspace || hold.OwnerKind != "run" ||
		hold.OwnerID == "" || hold.DeviceID != session.DeviceID || session.Owner.Kind != "run" ||
		session.Owner.RunID != hold.OwnerID {
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if (input.ControllerArtifact != "" || input.ControllerTestArtifact != "" || controllerPlan != nil) &&
		session.Capture.Facts.Platform != "harmony" {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_SCOPE_INVALID")
	}
	return n.closeSession(ctx, workspace, sessionID, true)
}

func (n *Netplane) CloseSessionSource(ctx context.Context, p authz.Principal, workspace, sessionID, requestID string, input contracts.NetworkCaptureSourceTerminationRequest) error {
	if err := p.Require("network.manual", workspace, true); err != nil {
		return err
	}
	if requestID == "" || input.PreparationID == "" {
		return errors.New("NETWORK_CAPTURE_SOURCE_INTENT_INVALID")
	}
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return err
	}
	if (input.ControllerArtifact != "" || input.ControllerTestArtifact != "") && session.Capture.Facts.Platform != "harmony" {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_SCOPE_INVALID")
	}
	return n.closeSession(ctx, workspace, sessionID, true)
}

func (n *Netplane) BeforePreparationClose(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device, authorization *providers.SourceRetirementAuthorization) (bool, error) {
	sessionID, owned, err := n.preparationCaptureSession(ctx, prep, device)
	if err != nil {
		return false, err
	}
	if !owned {
		return true, nil
	}
	if err := n.closeSession(ctx, prep.WorkspaceID, sessionID, true); err != nil {
		return false, err
	}
	return true, nil
}

func (n *Netplane) BeforePreparationSourceClose(ctx context.Context, prep contracts.PreparationRecord, resource contracts.ResourceClosure, authorization providers.SourceRetirementAuthorization) error {
	if authorization.WorkspaceID != prep.WorkspaceID || authorization.SourceResourceID == "" ||
		resource.ResourceID != authorization.SourceResourceID || resource.OwnerID != prep.PreparationID {
		return errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
	}
	return nil
}

func (n *Netplane) preparationCaptureSession(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device) (string, bool, error) {
	if device.Platform != "android" && device.Platform != "harmony" {
		return "", false, nil
	}
	var captureID, workspaceID, preparationID string
	switch device.Platform {
	case "android":
		if n.AndroidCapture == nil {
			return "", false, nil
		}
		var owner androidCaptureOwner
		if _, err := n.DB.Get(ctx, "android_capture_owner", device.DeviceID, &owner); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return "", false, nil
			}
			return "", false, err
		}
		if owner.CaptureID == "" {
			return "", false, nil
		}
		record, _, err := n.AndroidCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
		if err != nil {
			return "", false, err
		}
		if record.Device.DeviceID != device.DeviceID || record.Capture.SessionID == "" {
			return "", false, errors.New("ANDROID_CAPTURE_CLEANUP_OWNER_CHANGED")
		}
		captureID, workspaceID, preparationID = record.Capture.CaptureID, record.Capture.WorkspaceID, record.Capture.Owner.PreparationID
		return n.preparationCaptureSessionID(ctx, prep, device, record.Capture.SessionID, captureID, workspaceID, preparationID)
	case "harmony":
		if n.HarmonyCapture == nil {
			return "", false, nil
		}
		var owner harmonyCaptureOwner
		if _, err := n.DB.Get(ctx, "harmony_capture_owner", device.DeviceID, &owner); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return "", false, nil
			}
			return "", false, err
		}
		if owner.CaptureID == "" {
			return "", false, nil
		}
		record, _, err := n.HarmonyCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
		if err != nil {
			return "", false, err
		}
		if record.Device.DeviceID != device.DeviceID || record.Plan.Owner.NetworkSessionID == "" {
			return "", false, errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
		}
		captureID, workspaceID, preparationID = owner.CaptureID, record.WorkspaceID, record.Plan.Owner.PreparationID
		return n.preparationCaptureSessionID(ctx, prep, device, record.Plan.Owner.NetworkSessionID, captureID, workspaceID, preparationID)
	default:
		return "", false, nil
	}
}

func (n *Netplane) preparationCaptureSessionID(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device, sessionID, captureID, workspaceID, preparationID string) (string, bool, error) {
	configured, err := captureConfigurationSource(prep)
	if err != nil {
		return "", false, err
	}
	if configured != preparationID || workspaceID != prep.WorkspaceID || prep.DeviceID != device.DeviceID {
		return "", false, errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
	}
	if sessionID == "" {
		return "", false, errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
	}
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, prep.WorkspaceID, &session); err != nil {
		return "", false, err
	}
	if session.DeviceID != device.DeviceID || session.Capture.Facts.NativeCaptureID != captureID {
		return "", false, errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
	}
	return sessionID, true, nil
}

func (n *Netplane) AfterPreparationSourceClose(ctx context.Context, prep contracts.PreparationRecord, resource contracts.ResourceClosure, authorization *providers.SourceRetirementAuthorization) error {
	if authorization == nil {
		return nil
	}
	if authorization.WorkspaceID != prep.WorkspaceID || resource.ResourceID != authorization.SourceResourceID ||
		resource.Status != "closed" || resource.ProofRef == "" {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
	}
	return nil
}
