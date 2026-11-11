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

// Only current ownership/recovery projections enter this graph. Foreign rows
// cannot hide a source owner by storing a different workspace column. Looking
// up referenced owner keys does not load or infer state from historical Runs.
const workspaceRetirementResourcesSQL = `WITH resources(kind,id,workspace,body) AS MATERIALIZED (
 SELECT kind,id,workspace,body FROM docs INDEXED BY docs_runtime_active WHERE ` + activeRuntimePredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_closure WHERE ` + recoveryClosurePredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_worker WHERE ` + workerRecoveryPredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_input_pending WHERE kind='input' AND json_extract(body,'$.settlement') IN ('running')
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_principal WHERE ` + recoveryPrincipalPredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_binding WHERE ` + recoveryBindingPredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_endpoint_unretired WHERE ` + unretiredEndpoint + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_open_flow WHERE ` + recoveryOpenFlowPredicate + `
)
SELECT EXISTS(SELECT 1 FROM resources r WHERE NOT (` + historicalExternalOutcomePredicate + `)
 AND (r.workspace=?1 OR EXISTS (
 SELECT 1 FROM json_tree(r.body) ref WHERE ref.type='text' AND (ref.value=?1 OR EXISTS (
 SELECT 1 FROM docs owner WHERE owner.kind IN ('run','attempt','hold','network_session','input','preparation','app_operation','app_source','app_recovery_action','executor_replacement')
 AND owner.id=ref.value AND owner.workspace=?1
 )))))`

// The caller holds the workspace admission gate against current RPC activity.
// Durable request receipts remain historical facts; only canonical live/recovery
// resources block this transaction. Neither history nor resources are moved.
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
	var active bool
	if err = tx.QueryRowContext(ctx, workspaceRetirementResourcesSQL, source.WorkspaceID).Scan(&active); err != nil {
		return retired, err
	}
	if active {
		return retired, errors.New("WORKSPACE_RESOURCE_ACTIVE")
	}
	source.RetiredInto = target.WorkspaceID
	if _, err = s.writeDocuments(ctx, tx, []Doc{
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
	s.notify()
	return source, nil
}
