package authority

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Operation is a read projection of the existing execution owners. It never
// creates a second status ledger, queries a device or resumes a producer.
func (a *Authority) Operation(ctx context.Context, workspace, id string) (contracts.DeviceOperation, error) {
	value, _, err := a.Store.Snapshot(ctx, func(snapshot context.Context) (any, error) {
		return a.readOperation(snapshot, workspace, id)
	})
	if err != nil {
		return contracts.DeviceOperation{}, err
	}
	return value.(contracts.DeviceOperation), nil
}

func (a *Authority) readOperation(snapshot context.Context, workspace, id string) (contracts.DeviceOperation, error) {
	var result contracts.DeviceOperation
	found := false
	for _, kind := range []string{"app_operation", "native_operation", "input"} {
		var raw json.RawMessage
		if _, err := a.Store.GetInWorkspace(snapshot, kind, id, workspace, &raw); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			return result, err
		}
		if found {
			return contracts.DeviceOperation{}, errors.New("DEVICE_OPERATION_ID_CONFLICT")
		}
		found = true
		switch kind {
		case "app_operation":
			var op contracts.AppOperation
			if err := contracts.DecodeJSON(raw, &op); err != nil {
				return result, err
			}
			state, code := "failed", op.ErrorCode
			switch op.State {
			case "preparing":
				state = "running"
			case "dispatching":
				state = "running"
			case "settled_ok":
				state = "succeeded"
			case "settled_error":
				state = "failed"
			case "failed":
				state = "failed"
			}
			if state == "failed" && code == "" {
				code = "APP_OPERATION_FAILED"
			}
			result = contracts.DeviceOperation{OperationID: op.OperationID, DeviceID: op.DeviceID, WorkspaceID: op.WorkspaceID, Kind: "app", State: state, StartedAt: op.CreatedAt, UpdatedAt: op.UpdatedAt, Code: code, Result: op}
		case "native_operation":
			var op contracts.NativeOperationJournal
			if err := contracts.DecodeJSON(raw, &op); err != nil {
				return result, err
			}
			state, code := op.Outcome.Status, op.Outcome.Code
			switch state {
			case "noop":
				state = "succeeded"
			case "running":
			case "succeeded":
			default:
				state = "failed"
				if code == "" {
					code = "NATIVE_OPERATION_FAILED"
				}
			}
			result = contracts.DeviceOperation{OperationID: op.OperationID, DeviceID: op.DeviceID, WorkspaceID: op.WorkspaceID, Kind: "native", State: state, StartedAt: op.StartedAt, UpdatedAt: op.FinishedAt, Code: code, Result: op.Outcome}
		case "input":
			var op contracts.NativeInput
			if err := contracts.DecodeJSON(raw, &op); err != nil {
				return result, err
			}
			result = OperationInput(workspace, op)
		}
	}
	if !found {
		return result, store.ErrNotFound
	}
	if err := contracts.Validate("DeviceOperation", result); err != nil {
		return result, err
	}
	return result, nil
}

func OperationInput(workspace string, input contracts.NativeInput) contracts.DeviceOperation {
	state, code := "failed", input.ErrorCode
	switch input.Settlement {
	case "running":
		state = "running"
	case "settled_ok":
		state = "succeeded"
	case "settled_error":
		state = "failed"
	}
	if state == "failed" && code == "" {
		code = "NATIVE_INPUT_FAILED"
	}
	updated := input.FinishedAt
	if updated == "" {
		updated = input.CreatedAt
	}
	return contracts.DeviceOperation{OperationID: input.InputID, DeviceID: input.DeviceID, WorkspaceID: workspace, Kind: "native", State: state, StartedAt: input.CreatedAt, UpdatedAt: updated, Code: code, Result: input}
}
