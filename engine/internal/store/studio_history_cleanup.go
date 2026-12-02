package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

var studioCleanupCollections = map[string]string{"runs": "run", "drafts": "case_draft", "versions": "case_version", "sessions": "network_session"}
var studioCleanupDefinitions = map[string]string{"runs": "Run", "drafts": "CaseDraft", "versions": "CaseVersion", "sessions": "NetworkSession"}

// A target is blocked when a live runtime row is the target itself or names it
// as an owner, or when a run target is still referenced by a live run.
const studioHistoryResourcesSQL = `SELECT DISTINCT json_extract(t.value,'$.kind'),json_extract(t.value,'$.id')
FROM json_each(?2) t WHERE EXISTS (
 SELECT 1 FROM docs INDEXED BY docs_runtime_active WHERE (` + activeRuntimePredicate + `) AND workspace=?1
 AND (id=json_extract(t.value,'$.id')
  OR json_extract(body,'$.ownerId')=json_extract(t.value,'$.id')
  OR (json_extract(t.value,'$.kind')='run' AND json_extract(body,'$.runId')=json_extract(t.value,'$.id'))
 ))`

// Scan live runtime rows once per bounded page/batch, never once for every
// rejected document. Both callers use one SQLite snapshot/transaction.
func studioHistoryBlockers(ctx context.Context, reader reader, workspace string, documents []contracts.StudioHistoryDeletion, closures []closureRecord) (map[string]string, error) {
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, closure := range closures {
		body := decodeClosureBody(closure.body)
		for _, target := range targets {
			if closure.ID != target.ID && body.OwnerID != target.ID && !(target.Kind == "run" && body.RunID == target.ID) {
				continue
			}
			blocked[target.Kind+":"+target.ID] = "STUDIO_HISTORY_RESOURCE_ACTIVE"
		}
	}
	return blocked, nil
}

// Eligibility in a read page is advisory. Delete rechecks the same graph in its
// write transaction, under the execution owners' registry gates.
func (s *Store) StudioHistoryBlockers(ctx context.Context, workspace string, documents []contracts.StudioHistoryDeletion) (map[string]string, error) {
	return studioHistoryBlockers(ctx, s.reader(ctx), workspace, documents, s.activeClosures(workspace))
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
	txn := s.beginMemory()
	defer txn.done()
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
	blocked, err := studioHistoryBlockers(ctx, tx, workspace, documents, txn.activeClosures(workspace))
	if err != nil {
		return err
	}
	if len(blocked) > 0 {
		return errors.New("STUDIO_HISTORY_RESOURCE_ACTIVE")
	}
	if _, err = s.writeDocuments(ctx, tx, txn, docs); err != nil {
		return err
	}
	if err = writeEvents(ctx, tx, []EventData{{Workspace: workspace, Kind: "studio.history_deleted", Subject: workspace, Data: map[string]any{"deleted": documents}}}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	txn.commit()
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

const studioHistoryBlockerDetailsSQL = `WITH targets(kind,id) AS (
 SELECT json_extract(value,'$.kind'),json_extract(value,'$.id') FROM json_each(?2)
), resources(kind,id,workspace,body) AS MATERIALIZED (
 SELECT kind,id,workspace,body FROM docs INDEXED BY docs_runtime_active WHERE (` + activeRuntimePredicate + `) AND workspace=?1
), matches(kind,id,workspace,matched,path) AS MATERIALIZED (
 SELECT DISTINCT t.kind,t.id,r.workspace,
 CASE WHEN r.id=t.id THEN t.id ELSE r.id END,
 CASE WHEN r.id=t.id THEN '$' WHEN json_extract(r.body,'$.ownerId')=t.id THEN '$.ownerId' ELSE '$.runId' END
 FROM targets t JOIN resources r ON r.id=t.id OR json_extract(r.body,'$.ownerId')=t.id
 OR (t.kind='run' AND json_extract(r.body,'$.runId')=t.id)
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
	items := []contracts.StudioHistoryBlocker{}
	for rows.Next() {
		var item contracts.StudioHistoryBlocker
		var device, scope, owner, status, resourceKind sql.NullString
		if err = rows.Scan(&item.Kind, &item.DocumentID, &item.WorkspaceID, &item.MatchedOwnerID, &item.ReferencePath, &device, &scope, &owner, &status, &resourceKind); err != nil {
			return result, err
		}
		item.DeviceID, item.OwnerScope, item.OwnerID, item.CurrentStatus, item.ResourceKind = device.String, scope.String, owner.String, status.String, resourceKind.String
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	for _, closure := range s.activeClosures(workspace) {
		body := decodeClosureBody(closure.body)
		path := ""
		switch {
		case closure.ID == id:
			path = "$"
		case body.OwnerID == id:
			path = "$.ownerId"
		case kind == "run" && body.RunID == id:
			path = "$.runId"
		}
		if path == "" {
			continue
		}
		matched := closure.ID
		if closure.ID == id {
			matched = id
		}
		item := contracts.StudioHistoryBlocker{
			Kind: kind, DocumentID: id, WorkspaceID: closure.workspace,
			MatchedOwnerID: matched, ReferencePath: path, DeviceID: body.DeviceID,
			OwnerScope: body.OwnerScope, OwnerID: body.OwnerID, CurrentStatus: body.Status,
			ResourceKind: body.Kind,
		}
		if after != nil && !studioBlockerPositionAfter(item, *after) {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		return studioBlockerLess(items[i], items[j])
	})
	deduped := items[:0]
	seen := map[StudioHistoryBlockerPosition]bool{}
	for _, item := range items {
		position := StudioHistoryBlockerPosition{item.Kind, item.DocumentID, item.MatchedOwnerID, item.ReferencePath}
		if seen[position] {
			continue
		}
		seen[position] = true
		deduped = append(deduped, item)
	}
	items = deduped
	if len(items) > limit {
		next := StudioHistoryBlockerPosition{items[limit-1].Kind, items[limit-1].DocumentID, items[limit-1].MatchedOwnerID, items[limit-1].ReferencePath}
		result.Next = &next
		items = items[:limit]
	}
	result.Items = append(result.Items, items...)
	return result, nil
}

func studioBlockerLess(a, b contracts.StudioHistoryBlocker) bool {
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	if a.DocumentID != b.DocumentID {
		return a.DocumentID < b.DocumentID
	}
	if a.MatchedOwnerID != b.MatchedOwnerID {
		return a.MatchedOwnerID < b.MatchedOwnerID
	}
	return a.ReferencePath < b.ReferencePath
}

func studioBlockerPositionAfter(item contracts.StudioHistoryBlocker, after StudioHistoryBlockerPosition) bool {
	if item.Kind != after.Kind {
		return item.Kind > after.Kind
	}
	if item.DocumentID != after.ID {
		return item.DocumentID > after.ID
	}
	if item.MatchedOwnerID != after.MatchedOwnerID {
		return item.MatchedOwnerID > after.MatchedOwnerID
	}
	return item.ReferencePath > after.ReferencePath
}
