package authority

import (
	"context"
	"errors"
	"reflect"
	"time"

	"dev.vilox/engine/internal/appsource"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// A human decision is deliberately separate from an app_execution_receipt:
// release does not establish any terminal result of the original native effect.
type appReleaseDecision struct {
	DecisionID  string                 `json:"decisionId"`
	PrincipalID string                 `json:"principalId"`
	At          string                 `json:"at"`
	Original    contracts.AppOperation `json:"original"`
}

func (a *Authority) ReleaseUnknownApp(ctx context.Context, workspace, principal, id string) (contracts.AppOperation, error) {
	op, err := a.AppOperation(ctx, workspace, id)
	if err != nil {
		return op, err
	}
	source, sourceErr := a.appSource(ctx, op)
	if sourceErr != nil {
		return op, sourceErr
	}
	if source.Native != nil {
		if principal == "" || op.State != "unknown" || op.Resolution != "unresolved" {
			return op, errors.New("APP_MANUAL_RELEASE_REQUIRES_UNKNOWN_OPERATION")
		}
		// A closed host process says nothing about a native SDK task. Read the
		// original input and require its actual native-session retirement.
		return a.ReconcileApp(ctx, workspace, id)
	}
	lock := a.lane(op.DeviceID)
	lock.Lock()
	defer lock.Unlock()
	var revision int64
	revision, err = a.Store.GetInWorkspace(ctx, "app_operation", id, workspace, &op)
	if err != nil {
		return op, err
	}
	if op.Resolution == "manually_released" {
		return op, nil
	}
	if principal == "" || op.State != "unknown" || op.Resolution != "unresolved" || a.AppSources == nil {
		return op, errors.New("APP_MANUAL_RELEASE_REQUIRES_UNKNOWN_OPERATION")
	}
	source, err = a.appSource(ctx, op)
	if err != nil {
		return op, err
	}
	if err = a.validateAppRecoveryOwner(ctx, op, source); err != nil {
		return op, err
	}
	snapshot, err := a.AppSources.Inspect(ctx, source.Binding)
	if err != nil {
		return op, err
	}
	if !appsource.CanManuallyRelease(snapshot) {
		return op, errors.New("APP_MANUAL_RELEASE_SOURCE_NOT_CLOSED")
	}
	var device contracts.Device
	dr, err := a.Store.Get(ctx, "device", op.DeviceID, &device)
	if err != nil {
		return op, err
	}
	var hold contracts.Hold
	hr, err := a.Store.GetInWorkspace(ctx, "hold", op.HoldID, workspace, &hold)
	if err != nil {
		return op, err
	}
	var closure contracts.ResourceClosure
	cr, err := a.Store.GetInWorkspace(ctx, "closure", id, workspace, &closure)
	if err != nil {
		return op, err
	}
	if device.ActiveInputID != "" || closure.OwnerID != id || closure.DeviceID != op.DeviceID || closure.Kind != "app_operation" || (hold.State != "active" && hold.State != "needs_attention") {
		return op, errors.New("APP_OPERATION_OWNER_OR_GENERATION_CHANGED")
	}
	decision := appReleaseDecision{DecisionID: "app_release_" + op.SourceID, PrincipalID: principal, At: store.Now(), Original: op}
	var prior appReleaseDecision
	_, err = a.Store.GetInWorkspace(ctx, "app_release_decision", decision.DecisionID, workspace, &prior)
	if err == nil {
		if prior.PrincipalID != principal || !reflect.DeepEqual(prior.Original, op) {
			return op, errors.New("APP_RELEASE_DECISION_CHANGED")
		}
		decision = prior
	} else if !errors.Is(err, store.ErrNotFound) {
		return op, err
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if errors.Is(err, store.ErrNotFound) {
		if err = a.Store.Batch(persist, []store.Doc{{Kind: "app_release_decision", ID: decision.DecisionID, Workspace: workspace, Value: decision, CreateOnly: true}}, "device.app_release_decided", id, nil); err != nil {
			return op, err
		}
	}
	closed, err := a.AppSources.CloseForManualRelease(persist, source.Binding)
	if err != nil || !appsource.CanManuallyRelease(closed) || closed.Gate != "closed" {
		if err == nil {
			err = errors.New("APP_MANUAL_RELEASE_SOURCE_NOT_CLOSED")
		}
		return op, err
	}
	if source.Artifact != "" {
		if err = removeAppArtifact(source); err != nil {
			return op, err
		}
	}
	op.Resolution, op.ReceiptID, op.UpdatedAt = "manually_released", decision.DecisionID, decision.At
	hold.State, hold.ReleaseProof = "released", decision.DecisionID
	device.HoldID = ""
	closure.Status, closure.ProofRef, closure.Reason = "closed", decision.DecisionID, "APP_MANUALLY_RELEASED_EFFECTS_UNKNOWN"
	err = a.Store.Batch(persist, []store.Doc{
		{Kind: "app_operation", ID: id, Workspace: workspace, Value: op, Expected: &revision},
		{Kind: "hold", ID: hold.HoldID, Workspace: workspace, Value: hold, Expected: &hr},
		{Kind: "device", ID: device.DeviceID, Value: device, Expected: &dr},
		{Kind: "closure", ID: id, Workspace: workspace, Value: closure, Expected: &cr},
	}, "device.app_manually_released", id, map[string]any{"decisionId": decision.DecisionID})
	return op, err
}
