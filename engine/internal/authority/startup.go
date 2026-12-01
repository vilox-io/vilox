package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

// Engine restart closes host attempts, not a phone. The next execution reset
// joins or replaces the retained native session before any new UI task.
func (a *Authority) Recover(ctx context.Context) error {
	if err := a.recoverNativeLifecycleSources(ctx); err != nil {
		return err
	}
	if err := a.recoverAppOperations(ctx); err != nil {
		return err
	}
	docs, err := a.Store.RunningInputs(ctx)
	if err != nil {
		return err
	}
	for _, doc := range docs {
		input := doc.Value.(contracts.NativeInput)
		input.Settlement, input.ErrorCode, input.FinishedAt = "interrupted", "ENGINE_RESTARTED", store.Now()
		doc.Value = input
		if err := a.Store.Batch(ctx, []store.Doc{doc}, "input.interrupted", doc.ID, nil); err != nil {
			return err
		}
	}

	devices, err := a.Store.List(ctx, "device", "")
	if err != nil {
		return err
	}
	for _, raw := range devices {
		var d contracts.Device
		if err := contracts.DecodeJSON(raw, &d); err != nil {
			return err
		}
		preparationDocs, err := a.interruptPreparation(ctx, d)
		if err != nil {
			return err
		}
		if d.PreparationID != "" {
			var preparation contracts.PreparationRecord
			revision, err := a.Store.Get(ctx, "preparation", d.PreparationID, &preparation)
			if err != nil {
				return err
			}
			// There is no surviving host closure call after this startup barrier.
			// Remote effects and their resources still need their original proof.
			if preparation.State == "closing" {
				preparation.State, preparation.UpdatedAt = "needs_attention", store.Now()
				if preparation.ErrorCode == "" {
					preparation.ErrorCode = "PREPARATION_CLOSE_INTERRUPTED"
				}
				preparationDocs = append(preparationDocs, store.Doc{Kind: "preparation", ID: preparation.PreparationID, Workspace: preparation.WorkspaceID,
					Value: preparation, Expected: &revision})
			}
			if retired, err := a.retirePreparationBinding(ctx, preparation, d, false); err != nil {
				return err
			} else if retired != nil {
				d = *retired
			}
		}
		if d.Readiness == nil {
			d.Readiness = map[string]contracts.Readiness{}
		}
		if d.SessionID != "" {
			d.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "Engine restarted; the executor will be reconnected on demand", SessionID: d.SessionID}
			if d.ActiveInputID != "" {
				d.Fenced = true
			}
		} else {
			d.Readiness["program"] = contracts.Readiness{Status: "needs_setup", Basis: "native executor is not prepared"}
		}
		preparationDocs = append(preparationDocs, store.Doc{Kind: "device", ID: d.DeviceID, Value: d})
		if err := a.Store.Batch(ctx, preparationDocs, "device.startup_recovered", d.DeviceID, nil); err != nil {
			return err
		}
	}
	return nil
}

func (a *Authority) recoverAppOperations(ctx context.Context) error {
	rows, err := a.Store.List(ctx, "app_operation", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var operation contracts.AppOperation
		if err = json.Unmarshal(raw, &operation); err != nil {
			return err
		}
		if operation.State != "preparing" && operation.State != "dispatching" && operation.State != "unknown" {
			continue
		}
		operation.State, operation.ErrorCode, operation.UpdatedAt = "failed", "ENGINE_RESTARTED", store.Now()
		docs := []store.Doc{{Kind: "app_operation", ID: operation.OperationID, Workspace: operation.WorkspaceID, Value: operation}}
		var hold contracts.Hold
		holdRevision, holdErr := a.Store.GetInWorkspace(ctx, "hold", operation.HoldID, operation.WorkspaceID, &hold)
		var device contracts.Device
		deviceRevision, deviceErr := a.Store.Get(ctx, "device", operation.DeviceID, &device)
		var closure contracts.ResourceClosure
		closureRevision, closureErr := a.Store.GetInWorkspace(ctx, "closure", operation.OperationID, operation.WorkspaceID, &closure)
		for _, loadErr := range []error{holdErr, deviceErr, closureErr} {
			if loadErr != nil && !errors.Is(loadErr, store.ErrNotFound) {
				return loadErr
			}
		}
		if holdErr == nil && deviceErr == nil && closureErr == nil &&
			device.HoldID == operation.HoldID &&
			hold.OwnerKind == "management" && hold.OwnerID == operation.OperationID &&
			(hold.State == "active" || hold.State == "needs_attention") &&
			closure.Kind == "app_operation" && closure.OwnerID == operation.OperationID && closure.DeviceID == operation.DeviceID {
			operation.Resolution, operation.Proof = "unresolved", "failed:"+operation.ErrorCode
			docs[0].Value = operation
			hold.State, hold.ReleaseProof = "released", operation.Proof
			device.HoldID = ""
			closure.Status, closure.ProofRef, closure.Reason = "closed", operation.Proof, operation.ErrorCode
			docs = append(docs,
				store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: operation.WorkspaceID, Value: hold, Expected: &holdRevision},
				store.Doc{Kind: "device", ID: device.DeviceID, Value: device, Expected: &deviceRevision},
				store.Doc{Kind: "closure", ID: operation.OperationID, Workspace: operation.WorkspaceID, Value: closure, Expected: &closureRevision},
			)
		}
		if err = a.Store.Batch(ctx, docs, "device.app_result", operation.OperationID, map[string]any{"state": operation.State}); err != nil {
			return err
		}
	}
	rows, err = a.Store.List(ctx, "input", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var input contracts.NativeInput
		if err = json.Unmarshal(raw, &input); err != nil {
			return err
		}
		if !sdkUnresolved(input) {
			continue
		}
		input.Settlement, input.ErrorCode, input.FinishedAt = "settled_error", "ENGINE_RESTARTED", store.Now()
		var hold contracts.Hold
		if _, err = a.Store.Get(ctx, "hold", input.HoldID, &hold); err != nil {
			return err
		}
		if err = a.Store.Put(ctx, "input", input.InputID, hold.WorkspaceID, input); err != nil {
			return err
		}
	}
	return nil
}
