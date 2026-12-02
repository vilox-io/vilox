package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// These are indexes over the authoritative documents, not another ownership
// ledger. SQLite maintains them in the same transaction as every document.
func (s *Store) installOwnerIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS docs_hold_device ON docs(json_extract(body,'$.deviceId'),created,id,json_extract(body,'$.ownerId')) WHERE kind='hold';
CREATE INDEX IF NOT EXISTS docs_input_owner ON docs(json_extract(body,'$.ownerId'),created,id) WHERE kind='input';
CREATE INDEX IF NOT EXISTS docs_input_unsettled ON docs(json_extract(body,'$.ownerId'),json_extract(body,'$.deviceId'),created,id) WHERE kind='input' AND json_extract(body,'$.settlement') IN ('running','interrupted');
DROP INDEX IF EXISTS docs_closure_owner;
CREATE INDEX IF NOT EXISTS docs_goal_owner ON docs(json_extract(body,'$.ownerId'),created,id) WHERE kind='goal';`)
	return err
}

// ListOwned preserves List's ordering and read snapshot while avoiding loading
// unrelated historical payloads. Kind is a fixed internal discriminator.
func (s *Store) ListOwned(ctx context.Context, kind, workspace string, owners ...string) ([]json.RawMessage, error) {
	if kind != "input" && kind != "closure" && kind != "goal" {
		return nil, errors.New("OWNED_DOCUMENT_KIND_UNSUPPORTED")
	}
	if len(owners) == 0 {
		return nil, errors.New("OWNED_DOCUMENT_OWNER_REQUIRED")
	}
	args := make([]any, 0, len(owners)+1)
	for _, owner := range owners {
		if owner == "" {
			return nil, errors.New("OWNED_DOCUMENT_OWNER_REQUIRED")
		}
		args = append(args, owner)
	}
	if memoryKind(kind) {
		return s.listMemory(kind, workspace, owners), nil
	}
	// The workspace index can otherwise win SQLite's cost estimate and scan
	// every historical owner in the workspace before applying this predicate.
	query := "SELECT body FROM docs INDEXED BY docs_" + kind + "_owner WHERE kind='" + kind + "' AND json_extract(body,'$.ownerId') IN (" + strings.TrimSuffix(strings.Repeat("?,", len(owners)), ",") + ")"
	if workspace != "" {
		query += " AND workspace=?"
		args = append(args, workspace)
	}
	query += " ORDER BY created,id"
	rows, err := s.reader(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []json.RawMessage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		result = append(result, json.RawMessage(raw))
	}
	return result, rows.Err()
}
