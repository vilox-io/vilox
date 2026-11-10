package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

var studioCleanupCollections = map[string]string{"runs": "run", "drafts": "case_draft", "versions": "case_version", "sessions": "network_session"}
var studioCleanupDefinitions = map[string]string{"runs": "Run", "drafts": "CaseDraft", "versions": "CaseVersion", "sessions": "NetworkSession"}

// Follow canonical ownership, including child attempts, rather than interpreting
// obsolete history fields as execution authority. Missing old fields neither
// create an owner nor provide a retirement proof for an existing resource.
// Historical interrupted inputs stay intact. As in LiveRuntimeResources, their
// still-live hold/source/closure, rather than the old settlement label, owns
// any outstanding recovery obligation.
const studioHistoryOwnershipSQL = `WITH targets(kind,id) AS (
 SELECT json_extract(value,'$.kind'),json_extract(value,'$.id') FROM json_each(?2)
), owners(kind,target,id) AS (
 SELECT kind,id,id FROM targets
 UNION SELECT t.kind,t.id,a.id FROM targets t JOIN docs a INDEXED BY docs_trace_attempt
 ON a.kind='attempt' AND a.workspace=?1 AND json_extract(a.body,'$.runId')=t.id WHERE t.kind='run'
), resources(kind,id,workspace,body) AS (
 SELECT kind,id,workspace,body FROM docs INDEXED BY docs_runtime_active WHERE (` + activeRuntimePredicate + `) AND kind='hold'
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_closure WHERE ` + recoveryClosurePredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_worker WHERE (` + workerRecoveryPredicate + `) AND coalesce(json_extract(body,'$.status'),'')='closed'
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_input_pending WHERE kind='input' AND json_extract(body,'$.settlement') IN ('running')
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_principal WHERE ` + recoveryPrincipalPredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_recovery_binding WHERE ` + recoveryBindingPredicate + `
 UNION ALL SELECT kind,id,workspace,body FROM docs INDEXED BY docs_endpoint_unretired WHERE ` + unretiredEndpoint + `
 )`

// External outcome/teardown obligations remain in the independent canonical
// resource inventory. They do not keep inactive invalid Run display documents
// alive. Every local authority reference still blocks, and the detailed locator
// retains the full graph above, including these external facts.
const studioHistoryResourcesSQL = studioHistoryOwnershipSQL + `, refs(value,external_fact) AS MATERIALIZED (
 SELECT DISTINCT ref.value,CASE WHEN r.kind='closure'
 AND json_extract(r.body,'$.kind') IN ('fixture','backend_effect','backend_result')
 AND json_type(r.body,'$.critical')='false' THEN 1 ELSE 0 END
 FROM resources r,json_tree(r.body) ref WHERE ref.type='text'
)
SELECT DISTINCT o.kind,o.target FROM owners o JOIN refs r ON r.value=o.id
WHERE o.kind!='run' OR r.external_fact=0`

// Scan the active reference graph once per bounded page/batch, never once for
// every rejected document. Both callers use one SQLite snapshot/transaction.
func studioHistoryBlockers(ctx context.Context, reader reader, workspace string, documents []contracts.StudioHistoryDeletion) (map[string]string, error) {
	type target struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	targets := make([]target, 0, len(documents))
	for _, document := range documents {
		targets = append(targets, target{studioCleanupCollections[document.Collection], document.DocumentID})
	}
	blocked := map[string]string{}
	if len(targets) == 0 {
		return blocked, nil
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return nil, err
	}
	rows, err := reader.QueryContext(ctx, studioHistoryResourcesSQL, workspace, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, id string
		if err = rows.Scan(&kind, &id); err != nil {
			return nil, err
		}
		blocked[kind+":"+id] = "STUDIO_HISTORY_RESOURCE_ACTIVE"
	}
	return blocked, rows.Err()
}

// Eligibility in a read page is advisory. Delete rechecks the same graph in its
// write transaction, under the execution owners' registry gates.
func (s *Store) StudioHistoryBlockers(ctx context.Context, workspace string, documents []contracts.StudioHistoryDeletion) (map[string]string, error) {
	return studioHistoryBlockers(ctx, s.reader(ctx), workspace, documents)
}

func (s *Store) DeleteInvalidStudioHistory(ctx context.Context, workspace string, documents []contracts.StudioHistoryDeletion) (result error) {
	defer func() {
		// A rejected cleanup request is a domain decision, not a durability failure.
		if result != nil && (strings.HasPrefix(result.Error(), "STUDIO_HISTORY_") || errors.Is(result, ErrConflict) || errors.Is(result, ErrNotFound)) {
			return
		}
		result = s.writeResult(ctx, result)
	}()
	if workspace == "" || len(documents) < 1 || len(documents) > 100 {
		return errors.New("STUDIO_HISTORY_SCOPE_INVALID")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	docs := make([]Doc, 0, len(documents))
	seen := map[string]bool{}
	for _, document := range documents {
		kind, definition := studioCleanupCollections[document.Collection], studioCleanupDefinitions[document.Collection]
		key := kind + ":" + document.DocumentID
		if kind == "" || document.DocumentID == "" || document.Revision < 1 || seen[key] {
			return errors.New("STUDIO_HISTORY_SCOPE_INVALID")
		}
		seen[key] = true
		var raw json.RawMessage
		var revision int64
		err = tx.QueryRowContext(ctx, "SELECT body,revision FROM docs WHERE kind=? AND id=? AND workspace=?", kind, document.DocumentID, workspace).Scan(&raw, &revision)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if revision != document.Revision {
			return ErrConflict
		}
		if contracts.Validate(definition, raw) == nil {
			return errors.New("STUDIO_HISTORY_DOCUMENT_VALID")
		}
		docs = append(docs, Doc{Kind: kind, ID: document.DocumentID, Workspace: workspace, Expected: &document.Revision, Delete: true})
	}
	blocked, err := studioHistoryBlockers(ctx, tx, workspace, documents)
	if err != nil {
		return err
	}
	if len(blocked) > 0 {
		return errors.New("STUDIO_HISTORY_RESOURCE_ACTIVE")
	}
	if _, err = s.writeDocuments(ctx, tx, docs); err != nil {
		return err
	}
	if err = writeEvents(ctx, tx, []EventData{{Workspace: workspace, Kind: "studio.history_deleted", Subject: workspace, Data: map[string]any{"deleted": documents}}}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.notify()
	return nil
}

// StudioHistoryBlockerPosition orders a current-ledger reference without an
// offset scan. API cursors also bind this position to the read snapshot's asOf.
type StudioHistoryBlockerPosition struct {
	Kind           string `json:"kind"`
	ID             string `json:"id"`
	MatchedOwnerID string `json:"matchedOwnerId"`
	ReferencePath  string `json:"referencePath"`
}

type StudioHistoryBlockerRows struct {
	Revision int64
	Items    []contracts.StudioHistoryBlocker
	Next     *StudioHistoryBlockerPosition
}

const studioHistoryBlockerDetailsSQL = studioHistoryOwnershipSQL + `, matches(kind,id,workspace,matched,path) AS MATERIALIZED (
 SELECT DISTINCT r.kind,r.id,r.workspace,ref.value,ref.fullkey FROM resources r,json_tree(r.body) ref
 JOIN owners o ON ref.type='text' AND ref.value=o.id
)
SELECT m.kind,m.id,m.workspace,m.matched,m.path,
 CASE WHEN json_type(d.body,'$.deviceId')='text' THEN json_extract(d.body,'$.deviceId') END,
 CASE WHEN json_type(d.body,'$.ownerScope')='text' THEN json_extract(d.body,'$.ownerScope') END,
 CASE WHEN json_type(d.body,'$.ownerId')='text' THEN json_extract(d.body,'$.ownerId') END,
 CASE WHEN json_type(d.body,'$.status')='text' THEN json_extract(d.body,'$.status')
      WHEN json_type(d.body,'$.state')='text' THEN json_extract(d.body,'$.state')
      WHEN json_type(d.body,'$.settlement')='text' THEN json_extract(d.body,'$.settlement')
      WHEN d.kind='principal' AND json_type(d.body,'$.revoked')='false' THEN 'not_revoked' END,
 CASE WHEN json_type(d.body,'$.kind')='text' THEN json_extract(d.body,'$.kind') END
 FROM matches m JOIN docs d ON d.kind=m.kind AND d.id=m.id AND d.workspace=m.workspace`

func (s *Store) StudioHistoryBlockerRows(ctx context.Context, workspace, collection, id string, after *StudioHistoryBlockerPosition, limit int) (StudioHistoryBlockerRows, error) {
	result := StudioHistoryBlockerRows{Items: []contracts.StudioHistoryBlocker{}}
	kind := studioCleanupCollections[collection]
	if kind == "" || workspace == "" || id == "" || limit < 1 || limit > 100 {
		return result, errors.New("STUDIO_HISTORY_SCOPE_INVALID")
	}
	reader := s.reader(ctx)
	err := reader.QueryRowContext(ctx, "SELECT revision FROM docs WHERE kind=? AND id=? AND workspace=?", kind, id, workspace).Scan(&result.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrNotFound
	}
	if err != nil {
		return result, err
	}
	raw, err := json.Marshal([]map[string]string{{"kind": kind, "id": id}})
	if err != nil {
		return result, err
	}
	query := studioHistoryBlockerDetailsSQL
	args := []any{workspace, string(raw)}
	if after != nil {
		query += ` WHERE (m.kind,m.id,m.matched,m.path)>(?,?,?,?)`
		args = append(args, after.Kind, after.ID, after.MatchedOwnerID, after.ReferencePath)
	}
	query += ` ORDER BY m.kind,m.id,m.matched,m.path LIMIT ?`
	args = append(args, limit+1)
	rows, err := reader.QueryContext(ctx, query, args...)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	var previous StudioHistoryBlockerPosition
	for rows.Next() {
		var item contracts.StudioHistoryBlocker
		var device, scope, owner, status, resourceKind sql.NullString
		if err = rows.Scan(&item.Kind, &item.DocumentID, &item.WorkspaceID, &item.MatchedOwnerID, &item.ReferencePath, &device, &scope, &owner, &status, &resourceKind); err != nil {
			return result, err
		}
		if len(result.Items) == limit {
			result.Next = &previous
			break
		}
		item.DeviceID, item.OwnerScope, item.OwnerID, item.CurrentStatus, item.ResourceKind = device.String, scope.String, owner.String, status.String, resourceKind.String
		result.Items = append(result.Items, item)
		previous = StudioHistoryBlockerPosition{item.Kind, item.DocumentID, item.MatchedOwnerID, item.ReferencePath}
	}
	return result, rows.Err()
}
