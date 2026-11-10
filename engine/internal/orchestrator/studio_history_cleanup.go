package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (o *Orchestrator) StudioHistoryRunActive(id string) bool {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	_, active := o.active[id]
	return active
}

// Run admission and cleanup share the existing owner gate. A live execution is
// never inferred from an obsolete history document, and cannot be deleted while
// its managed execution is still registered.
func (o *Orchestrator) DeleteInvalidStudioHistory(ctx context.Context, workspace string, documents []contracts.StudioHistoryDeletion) error {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	for _, document := range documents {
		if document.Collection == "runs" {
			if _, active := o.active[document.DocumentID]; active {
				return errors.New("STUDIO_HISTORY_RUN_ACTIVE")
			}
		}
	}
	return o.Store.DeleteInvalidStudioHistory(ctx, workspace, documents)
}

// Registry membership is a current execution-owner fact, separate from the
// SQLite history snapshot. No stored Run body is decoded for this observation.
func (o *Orchestrator) StudioHistoryRunBlocker(id string) *contracts.StudioHistoryBlocker {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	run, active := o.active[id]
	if !active {
		return nil
	}
	return &contracts.StudioHistoryBlocker{Kind: "run_registry", DocumentID: id, WorkspaceID: run.workspace, MatchedOwnerID: id, OwnerScope: "run", OwnerID: id, CurrentStatus: "registered"}
}
