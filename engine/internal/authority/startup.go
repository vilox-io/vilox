package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

// ResetOnStart turns every unfinished or legacy-uncertain record from a dead
// Engine into terminal history. Live device inventory is recreated by the next
// platform refresh; durable aliases remain in their separate records.
func (a *Authority) ResetOnStart(ctx context.Context) error {
	now := store.Now()
	workspaceRows, err := a.Store.List(ctx, "workspace", "")
	if err != nil {
		return err
	}
	scopes := make([]string, 0, len(workspaceRows))
	for _, raw := range workspaceRows {
		var workspace contracts.Workspace
		if err = json.Unmarshal(raw, &workspace); err != nil {
			return err
		}
		scopes = append(scopes, workspace.WorkspaceID)
	}

	docs := []store.Doc{}
	holds, err := a.Store.HoldsForReset(ctx)
	if err != nil {
		return err
	}
	for _, source := range holds {
		var hold contracts.Hold
		if err = json.Unmarshal(source.Body, &hold); err != nil {
			return err
		}
		hold.State, hold.ReleaseProof = "released", "engine-restarted"
		docs = append(docs, store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: hold.WorkspaceID, Value: hold, Expected: &source.Revision})
		var closure contracts.ResourceClosure
		closureRevision, closureErr := a.Store.GetInWorkspace(ctx, "closure", hold.HoldID, hold.WorkspaceID, &closure)
		if closureErr == nil {
			closure.Status, closure.ProofRef, closure.Reason = "closed", hold.ReleaseProof, "ENGINE_RESTARTED"
			docs = append(docs, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: hold.WorkspaceID, Value: closure, Expected: &closureRevision})
		} else if !errors.Is(closureErr, store.ErrNotFound) {
			return closureErr
		}
	}

	operations, err := a.Store.AppOperationsForReset(ctx)
	if err != nil {
		return err
	}
	for _, source := range operations {
		var operation contracts.AppOperation
		if err = json.Unmarshal(source.Body, &operation); err != nil {
			return err
		}
		changed := false
		switch operation.State {
		case "preparing", "dispatching", "unknown":
			operation.State = "failed"
			if operation.ErrorCode == "" {
				operation.ErrorCode = "ENGINE_RESTARTED"
			}
			operation.Resolution = "terminal_error"
			changed = true
		case "failed":
			// Older builds persisted failed app operations as unresolved and
			// left their device pointer and hold for a manual recovery that no
			// longer exists. Keep the original platform error and make the
			// failure terminal here.
			if operation.ErrorCode == "" {
				operation.ErrorCode = "APP_OPERATION_FAILED"
				changed = true
			}
			if operation.Resolution != "terminal_error" && operation.Resolution != "not_dispatched" {
				operation.Resolution = "terminal_error"
				changed = true
			}
		default:
			continue
		}
		if operation.Proof == "" || operation.Proof == "unresolved" {
			operation.Proof = "failed:" + operation.ErrorCode
			changed = true
		}
		if changed {
			operation.UpdatedAt = now
			docs = append(docs, store.Doc{Kind: "app_operation", ID: operation.OperationID, Workspace: operation.WorkspaceID, Value: operation, Expected: &source.Revision})
		}
		var closure contracts.ResourceClosure
		closureRevision, closureErr := a.Store.GetInWorkspace(ctx, "closure", operation.OperationID, operation.WorkspaceID, &closure)
		if closureErr == nil {
			if closure.Status != "closed" {
				closure.Status, closure.ProofRef, closure.Reason = "closed", operation.Proof, operation.ErrorCode
				docs = append(docs, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: operation.WorkspaceID, Value: closure, Expected: &closureRevision})
			}
		} else if !errors.Is(closureErr, store.ErrNotFound) {
			return closureErr
		}
	}

	runs, err := a.Store.UnsealedRunsForReset(ctx)
	if err != nil {
		return err
	}
	for _, source := range runs {
		var run contracts.Run
		if err = json.Unmarshal(source.Body, &run); err != nil {
			return err
		}
		run.Lifecycle, run.SealedAt = "failed", now
		run.Verdict = contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"ENGINE_RESTARTED"}, Flags: []string{}}
		docs = append(docs, store.Doc{Kind: "run", ID: run.RunID, Workspace: run.WorkspaceID, Value: run, Expected: &source.Revision})
	}

	attempts, err := a.Store.UnsealedAttemptsForReset(ctx)
	if err != nil {
		return err
	}
	for _, source := range attempts {
		var attempt contracts.Attempt
		if err = json.Unmarshal(source.Body, &attempt); err != nil {
			return err
		}
		attempt.Lifecycle, attempt.SealedAt, attempt.FinishedAt = "failed", now, now
		attempt.Verdict = contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"ENGINE_RESTARTED"}, Flags: []string{}}
		docs = append(docs, store.Doc{Kind: "attempt", ID: attempt.AttemptID, Workspace: source.Workspace, Value: attempt, Expected: &source.Revision})
	}

	inputs, err := a.Store.UnsettledInputsForReset(ctx)
	if err != nil {
		return err
	}
	for _, source := range inputs {
		var input contracts.NativeInput
		if err = json.Unmarshal(source.Body, &input); err != nil {
			return err
		}
		input.Settlement, input.ErrorCode, input.FinishedAt = "settled_error", "ENGINE_RESTARTED", now
		docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Workspace: source.Workspace, Value: input, Expected: &source.Revision})
	}

	devices, err := a.Store.List(ctx, "device", "")
	if err != nil {
		return err
	}
	for _, raw := range devices {
		var device contracts.Device
		if err = json.Unmarshal(raw, &device); err != nil {
			return err
		}
		revision, err := a.Store.Get(ctx, "device", device.DeviceID, &contracts.Device{})
		if err != nil {
			return err
		}
		docs = append(docs, store.Doc{Kind: "device", ID: device.DeviceID, Delete: true, Expected: &revision})
	}
	return a.Store.BatchEvents(ctx, docs, "engine.reset", "", map[string]any{
		"reason": "ENGINE_RESTARTED",
	}, scopes)
}
