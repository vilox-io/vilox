package orchestrator

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

type attemptSourceRetirement struct {
	SourceID       string `json:"sourceId"`
	WorkspaceID    string `json:"workspaceId"`
	RunID          string `json:"runId"`
	AttemptID      string `json:"attemptId"`
	DeviceID       string `json:"deviceId"`
	SessionID      string `json:"sessionId"`
	HoldID         string `json:"holdId"`
	DefinitionHash string `json:"definitionHash"`
	AppID          string `json:"appId"`
	InputID        string `json:"inputId"`
}

// The source owner first closes admission and joins the previous generation.
// Only a real termination of the frozen App can separate two client processes
// that reconnect through the same route. Its original ledger ID is durable
// before dispatch; unknown results never authorize a fresh ID or source open.
func (o *Orchestrator) prepareAttemptSourceClient(ctx context.Context, run contracts.Run, definition workersup.Definition, attempt contracts.Attempt, hold contracts.Hold, session string, client contracts.NetworkEndpointClient) error {
	var selected contracts.NetworkSession
	if _, err := o.Store.GetInWorkspace(ctx, "network_session", session, run.WorkspaceID, &selected); err != nil {
		return err
	}
	if selected.Capture.Scope.Requested.Kind != "host-route" {
		return nil
	}
	budget, err := frozenAttemptNetworkLifecycleBudget(definition)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	source, required, err := o.Net.PrepareAttemptSource(ctx, run.WorkspaceID, session, attempt.DeviceID, run.RunID, attempt.AttemptID, client)
	if err != nil {
		return err
	}
	if !required {
		return errors.New("SOURCE_CLIENT_SELECTION_CHANGED")
	}
	if source.SourceID == "" || source.WorkspaceID != run.WorkspaceID || source.RunID != run.RunID || source.AttemptID != attempt.AttemptID || source.DeviceID != attempt.DeviceID || source.SessionID != session || source.ClientGeneration != hold.HoldID || source.DefinitionHash != client.DefinitionHash || source.AppID != client.AppID {
		return errors.New("SOURCE_CLIENT_OWNER_UNCONFIRMED")
	}
	plan := attemptSourceRetirement{SourceID: source.SourceID, WorkspaceID: run.WorkspaceID, RunID: run.RunID, AttemptID: attempt.AttemptID, DeviceID: attempt.DeviceID, SessionID: session, HoldID: hold.HoldID, DefinitionHash: client.DefinitionHash, AppID: client.AppID, InputID: store.ID("app_source_retire")}
	var prior attemptSourceRetirement
	_, readErr := o.Store.GetInWorkspace(ctx, "attempt_source_retirement", source.SourceID, run.WorkspaceID, &prior)
	if readErr == nil {
		expected := plan
		expected.InputID = prior.InputID
		if prior != expected || prior.InputID == "" {
			return errors.New("SOURCE_CLIENT_RETIREMENT_CHANGED")
		}
		plan = prior
	} else if errors.Is(readErr, store.ErrNotFound) {
		if err := o.Store.Batch(ctx, []store.Doc{{Kind: "attempt_source_retirement", ID: source.SourceID, Workspace: run.WorkspaceID, Value: plan, CreateOnly: true}}, "source.client_retirement_planned", source.SourceID, map[string]any{"inputId": plan.InputID}); err != nil {
			return err
		}
	} else {
		return readErr
	}
	input, err := o.Authority.Input(ctx, run.WorkspaceID, hold.HoldID, attempt.AttemptID, plan.InputID, "terminate", map[string]any{"app": plan.AppID}, "")
	if err != nil || input.Settlement != "settled_ok" {
		return errors.Join(err, errors.New("SOURCE_CLIENT_TERMINATION_UNCONFIRMED"))
	}
	return o.Net.ConfirmAttemptSourceClient(ctx, run.WorkspaceID, source.SourceID, plan.InputID)
}

// Only the still-live execution owner calls this after it has retired author
// operations and knows it never entered ExecuteAttempt. The caller sets its
// dispatch flag before entering that function; any error after entry remains
// potentially started. Missing rows or a host restart never prove this fact.
func (o *Orchestrator) retireUnstartedAttemptWorker(ctx context.Context, workspace string, attempt contracts.Attempt) error {
	var operations contracts.ResourceClosure
	revision, err := o.Store.GetInWorkspace(ctx, "closure", attempt.AttemptID+":operations", workspace, &operations)
	if err != nil || operations.Kind != "attempt_operations" || operations.OwnerScope != "attempt" || operations.OwnerID != attempt.AttemptID || operations.DeviceID != attempt.DeviceID || !operations.Critical || operations.Status != "closed" || operations.ProofRef == "" {
		return errors.Join(err, errors.New("ATTEMPT_OPERATIONS_NOT_RETIRED"))
	}
	resource := contracts.ResourceClosure{ResourceID: attempt.AttemptID + ":worker", Kind: "worker_context", OwnerScope: "attempt", OwnerID: attempt.AttemptID, DeviceID: attempt.DeviceID, Critical: true, RequiredForVerdict: true, Status: "closed", ProofRef: "worker-context-not-started:" + attempt.AttemptID, Reason: "execution owner retired before dispatching a Worker context"}
	return o.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: operations.ResourceID, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource, CreateOnly: true}}, "worker.context_not_started", attempt.AttemptID, nil)
}
