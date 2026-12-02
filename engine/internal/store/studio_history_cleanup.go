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
func studioHistoryBlockers(ctx context.Context, reader reader, workspace string, documents []contracts.StudioHistoryDeletion, closures []closureRecord, holds []runtimeHold) (map[string]string, error) {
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
	for _, hold := range holds {
		for _, target := range targets {
			if hold.ID != target.ID && hold.Value.OwnerID != target.ID && !(target.Kind == "run" && hold.RunID == target.ID) {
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
	return studioHistoryBlockers(ctx, s.reader(ctx), workspace, documents, s.activeClosures(workspace), s.activeRuntimeHolds(workspace))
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
	memory := txn.all()
	blocked, err := studioHistoryBlockers(ctx, tx, workspace, documents, activeClosureRecords(memory, workspace), activeRuntimeHoldsFromRecords(memory, workspace))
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
