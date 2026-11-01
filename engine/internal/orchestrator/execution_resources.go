package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

func (o *Orchestrator) retireExecutionResource(ctx context.Context, workspace string, expected contracts.ResourceClosure, failure error) error {
	var resource contracts.ResourceClosure
	revision, err := o.Store.Get(ctx, "closure", expected.ResourceID, &resource)
	if err != nil {
		return err
	}
	if resource.OwnerScope != expected.OwnerScope || resource.OwnerID != expected.OwnerID || resource.DeviceID != expected.DeviceID || resource.Kind != expected.Kind || !resource.Critical {
		return errors.New("EXECUTION_RESOURCE_OWNER_MISMATCH")
	}
	if resource.Status == "closed" && resource.ProofRef != "" {
		return nil
	}
	resource.Status = "closed"
	resource.ProofRef = store.ID("producer_closed")
	resource.Reason = "managed source retired; no further work can be admitted from this source"
	if failure != nil {
		resource.Status = "unresolved"
		resource.ProofRef = ""
		resource.Reason = failure.Error()
	}
	err = o.Store.Batch(ctx, []store.Doc{{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource, Expected: &revision}}, "execution.resource_retired", resource.ResourceID, map[string]any{"status": resource.Status})
	return errors.Join(failure, err)
}

// The caller has returned from the worker or exploration loop. Revocation cuts
// off future requests; draining closes handlers accepted before revocation.
func (o *Orchestrator) retireAttemptOperations(ctx context.Context, workspace string, attempt contracts.Attempt) error {
	var credentialErr error
	if o.Auth == nil {
		credentialErr = errors.New("ATTEMPT_AUTHORITY_UNAVAILABLE")
	} else {
		credentialErr = o.Auth.RevokeAttempt(ctx, attempt.AttemptID, workspace)
	}
	operationErr := o.closeAttemptOps(attempt.AttemptID)
	var webErr error
	if credentialErr == nil && operationErr == nil && o.Authority.WebViews != nil {
		inputs, readErr := o.Authority.Inputs(ctx, attempt.RunID)
		webErr = readErr
		refs := []string{}
		if readErr == nil {
			for _, input := range inputs {
				if input.AttemptID != attempt.AttemptID || input.Settlement != "settled_ok" || (input.Operation != "web.click" && input.Operation != "web.fill" && input.Operation != "web.scroll") {
					continue
				}
				ref, err := o.Authority.WebViews.EvidenceForInput(ctx, workspace, input.InputID)
				if err != nil {
					webErr = errors.Join(webErr, err)
				} else {
					refs = append(refs, ref)
				}
			}
			if webErr == nil {
				webErr = o.addAttemptEvidence(ctx, workspace, attempt.AttemptID, refs)
			}
			if webErr == nil {
				webErr = o.Authority.WebViews.CloseAttempt(ctx, workspace, attempt.AttemptID)
			}
		}
	}
	var sdkErr error
	if credentialErr == nil && operationErr == nil && o.SDK != nil {
		sdkErr = o.SDK.CloseAttempt(ctx, workspace, attempt.AttemptID)
	}
	return o.retireExecutionResource(ctx, workspace, lifecycle.AttemptOperationsResource(attempt), errors.Join(credentialErr, operationErr, webErr, sdkErr))
}

func (o *Orchestrator) retireDeviceExecution(ctx context.Context, workspace string, hold contracts.Hold) error {
	return o.retireExecutionResource(ctx, workspace, lifecycle.DeviceExecutionResource(hold), o.Authority.CloseWebDevice(ctx, workspace, hold.OwnerID, hold.DeviceID))
}

// Startup runs after the UID singleton is acquired and before serving clients.
// Previous Go handlers are gone; revocation rejects surviving author children.
// This closes local sources only, never remote effects or native input facts.
func (o *Orchestrator) recoverExecutionResources(ctx context.Context, run contracts.Run) error {
	if err := o.Auth.RevokeAttempts(ctx, run.AttemptIDs, run.WorkspaceID); err != nil {
		return err
	}
	if o.Authority != nil && o.Authority.WebViews != nil {
		if err := o.Authority.WebViews.RecoverOwner(ctx, run.WorkspaceID, run.RunID); err != nil {
			return err
		}
	}
	attempts := map[string]bool{}
	for _, id := range run.AttemptIDs {
		attempts[id] = true
	}
	owners := append([]string{run.RunID}, run.AttemptIDs...)
	rows, err := o.Store.PendingRecoveryClosures(ctx, run.WorkspaceID, owners...)
	if err != nil {
		return err
	}
	docs := []store.Doc{}
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if err = json.Unmarshal(raw, &resource); err != nil {
			return err
		}
		ownedRun := resource.OwnerScope == "run" && resource.OwnerID == run.RunID
		ownedAttempt := resource.OwnerScope == "attempt" && attempts[resource.OwnerID]
		if !ownedRun && !ownedAttempt || resource.Status == "closed" {
			continue
		}
		switch resource.Kind {
		case "device_execution", "attempt_operations", "backend_transport":
			resource.Status = "closed"
			resource.ProofRef = "host-restart-local-source-closed:" + store.ID("proof")
			resource.Reason = "prior local host exited; managed author credentials revoked"
		case "backend_effect", "fixture":
			if resource.Status != "pending" {
				continue
			}
			resource.Status = "unresolved"
			resource.Reason = "host interruption does not establish remote effect or fixture teardown"
		case "backend_result":
			if resource.Status == "unresolved" && resource.Reason == "host interruption did not complete a protected author response" {
				continue
			}
			resource.Status = "unresolved"
			resource.Reason = "host interruption did not complete a protected author response"
		default:
			continue
		}
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: run.WorkspaceID, Value: resource})
	}
	if len(docs) == 0 {
		return nil
	}
	return o.Store.Batch(ctx, docs, "execution.sources_recovered", run.RunID, map[string]any{"remoteEffectsUnchanged": true})
}
