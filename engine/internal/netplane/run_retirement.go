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
		resource.ResourceID != authorization.SourceResourceID {
		return errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
	}
	return nil
}

func (n *Netplane) preparationCaptureSession(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device) (string, bool, error) {
	return "", false, nil
}

func (n *Netplane) AfterPreparationSourceClose(ctx context.Context, prep contracts.PreparationRecord, resource contracts.ResourceClosure, authorization *providers.SourceRetirementAuthorization) error {
	if authorization == nil {
		return nil
	}
	if authorization.WorkspaceID != prep.WorkspaceID || resource.ResourceID != authorization.SourceResourceID {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
	}
	return nil
}
