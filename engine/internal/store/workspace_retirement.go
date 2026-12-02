package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

func requireActiveWorkspace(ctx context.Context, view reader, workspace string) error {
	var raw json.RawMessage
	if err := view.QueryRowContext(ctx, "SELECT body FROM docs WHERE kind='workspace' AND id=? AND workspace=?", workspace, workspace).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var current contracts.Workspace
	if err := contracts.DecodeJSON(raw, &current); err != nil {
		return err
	}
	if current.WorkspaceID != workspace {
		return errors.New("WORKSPACE_IDENTITY_MISMATCH")
	}
	if current.RetiredInto != "" {
		return errors.New("WORKSPACE_RETIRED")
	}
	return nil
}

func (s *Store) RequireActiveWorkspace(ctx context.Context, workspace string) error {
	return requireActiveWorkspace(ctx, s.reader(ctx), workspace)
}

// Only live in-process resources block retirement.
const workspaceRetirementResourcesSQL = `SELECT EXISTS(SELECT 1 FROM docs INDEXED BY docs_runtime_active WHERE (` + activeRuntimePredicate + `) AND workspace=?1)`

// The caller holds the workspace admission gate against current RPC activity.
// Durable request receipts remain historical facts; only live runtime resources
// block this transaction. Neither history nor resources are moved.
func (s *Store) RetireWorkspace(ctx context.Context, source contracts.Workspace, sourceRevision int64, target contracts.Workspace, targetRevision int64) (retired contracts.Workspace, result error) {
	defer func() {
		if result != nil && (strings.HasPrefix(result.Error(), "WORKSPACE_") || errors.Is(result, ErrConflict) || errors.Is(result, ErrNotFound)) {
			return
		}
		result = s.writeResult(ctx, result)
	}()
	if source.WorkspaceID == "" || target.WorkspaceID == "" || source.WorkspaceID == target.WorkspaceID || sourceRevision < 1 || targetRevision < 1 {
		return retired, errors.New("WORKSPACE_RETIRE_SCOPE_INVALID")
	}
	if source.RetiredInto != "" {
		return retired, errors.New("WORKSPACE_RETIRED")
	}
	if target.RetiredInto != "" {
		return retired, errors.New("WORKSPACE_RETIRE_TARGET_RETIRED")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return retired, err
	}
	defer tx.Rollback()
	txn := s.beginMemory()
	defer txn.done()
	var active bool
	if err = tx.QueryRowContext(ctx, workspaceRetirementResourcesSQL, source.WorkspaceID).Scan(&active); err != nil {
		return retired, err
	}
	memory := txn.all()
	if active || len(activeClosureRecords(memory, source.WorkspaceID)) > 0 || len(activeRuntimeHoldsFromRecords(memory, source.WorkspaceID)) > 0 {
		return retired, errors.New("WORKSPACE_RESOURCE_ACTIVE")
	}
	source.RetiredInto = target.WorkspaceID
	if _, err = s.writeDocuments(ctx, tx, txn, []Doc{
		{Kind: "workspace", ID: target.WorkspaceID, Workspace: target.WorkspaceID, Expected: &targetRevision, ReadOnly: true},
		{Kind: "workspace", ID: source.WorkspaceID, Workspace: source.WorkspaceID, Expected: &sourceRevision, Value: source},
	}); err != nil {
		return retired, err
	}
	if err = writeEvents(ctx, tx, []EventData{{Workspace: source.WorkspaceID, Kind: "workspace.retired", Subject: source.WorkspaceID, Data: map[string]any{"retiredInto": target.WorkspaceID}}}); err != nil {
		return retired, err
	}
	if err = tx.Commit(); err != nil {
		return retired, err
	}
	txn.commit()
	s.notify()
	return source, nil
}
