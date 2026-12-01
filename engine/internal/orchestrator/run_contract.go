package orchestrator

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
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
	if contracts.DecodeJSON(raw, &run) != nil || run.WorkspaceID != workspace {
		return contracts.Run{}, 0, errors.New("STORED_RUN_INVALID")
	}
	return run, revision, nil
}
