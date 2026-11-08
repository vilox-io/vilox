package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// Validate original stored bytes before decoding required fields into Go zero
// values. Invalid documents remain original history, never executable inputs.
func (o *Orchestrator) storedRun(ctx context.Context, workspace, id string) (contracts.Run, int64, error) {
	var raw json.RawMessage
	revision, err := o.Store.GetScoped(ctx, "run", id, workspace, &raw)
	if err != nil {
		return contracts.Run{}, 0, err
	}
	if contracts.Validate("Run", raw) != nil {
		return contracts.Run{}, 0, errors.New("STORED_RUN_INVALID")
	}
	var run contracts.Run
	if contracts.DecodeJSON(raw, &run) != nil || run.RunID != id || run.WorkspaceID != workspace {
		return contracts.Run{}, 0, errors.New("STORED_RUN_INVALID")
	}
	return run, revision, nil
}

// The rejection index contains only identities and a public fixed code. Neither
// a schema error (which can include values) nor the original body is copied.
func (o *Orchestrator) rejectRecoveryRun(ctx context.Context, source store.RunRecoveryDocument, documentID, code string) error {
	slog.WarnContext(ctx, "Stored Run is not executable under the current contract", "runId", source.ID, "workspaceId", source.Workspace, "documentId", documentID, "code", code)
	return o.Store.Put(ctx, "run_rejection", source.ID, source.Workspace, map[string]any{"runId": source.ID, "workspaceId": source.Workspace, "documentId": documentID, "code": code, "schemaHash": contracts.SchemaHash, "bodySha256": digest.Hash(source.Body)})
}

func (o *Orchestrator) validateRecoveryRun(ctx context.Context, raw json.RawMessage, run contracts.Run) (string, string, error) {
	if contracts.Validate("Run", raw) != nil {
		return run.RunID, "STORED_RUN_INVALID", nil
	}
	if run.RunID == "" || run.WorkspaceID == "" {
		return run.RunID, "STORED_RUN_INVALID", nil
	}
	for _, id := range run.AttemptIDs {
		var bytes json.RawMessage
		if _, err := o.Store.GetScoped(ctx, "attempt", id, run.WorkspaceID, &bytes); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return id, "STORED_ATTEMPT_INVALID", nil
			}
			return "", "", err
		}
		if contracts.Validate("Attempt", bytes) != nil {
			return id, "STORED_ATTEMPT_INVALID", nil
		}
		var attempt contracts.Attempt
		if contracts.DecodeJSON(bytes, &attempt) != nil || attempt.AttemptID != id || attempt.RunID != run.RunID || attempt.DefinitionHash != run.DefinitionHash {
			return id, "STORED_ATTEMPT_INVALID", nil
		}
		assignment, exists := assignmentFor(run, attempt.CellID)
		if !exists || assignment.DeviceID != attempt.DeviceID || assignment.AssignmentRevision != attempt.AssignmentRevision || !contains(assignment.AttemptIDs, id) {
			return id, "STORED_ATTEMPT_INVALID", nil
		}
	}
	if run.Kind != "exploration" {
		var bytes json.RawMessage
		if _, err := o.Store.GetScoped(ctx, "run_plan", run.RunID, run.WorkspaceID, &bytes); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return run.RunID, "STORED_RUN_PLAN_INVALID", nil
			}
			return "", "", err
		}
		if contracts.Validate("RunPlan", bytes) != nil {
			return run.RunID, "STORED_RUN_PLAN_INVALID", nil
		}
		if _, err := o.runPlan(ctx, run); err != nil {
			return run.RunID, "STORED_RUN_PLAN_INVALID", nil
		}
	}
	return "", "", nil
}
