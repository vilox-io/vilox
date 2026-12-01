package store

import (
	"context"
	"encoding/json"
	"errors"
)

// Damaged unrelated principals remain outside credential lookups, just as in
// the exact token index. An attempt principal is selected regardless of role.
const recoveryPrincipalPredicate = `kind='principal' AND CASE WHEN json_valid(body) THEN
 coalesce(json_extract(body,'$.revoked'),0)=0 AND coalesce(json_extract(body,'$.attemptId'),'')!='' ELSE 0 END`

// These indexes contain only projections of the canonical documents. They do
// not introduce a recovery owner or rewrite historical state during startup.
func (s *Store) installRecoveryIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
DROP INDEX IF EXISTS docs_recovery_worker;
DROP INDEX IF EXISTS docs_recovery_closure;
CREATE INDEX IF NOT EXISTS docs_recovery_principal ON docs(workspace,json_extract(body,'$.attemptId'),created,id) WHERE `+recoveryPrincipalPredicate+`;`)
	if err != nil {
		return err
	}
	return s.installNetworkRecoveryIndexes(ctx)
}

const attemptPrincipalsSQL = `SELECT body FROM docs INDEXED BY docs_recovery_principal
 WHERE ` + recoveryPrincipalPredicate + ` AND workspace=?
 AND json_extract(body,'$.attemptId') IN (SELECT value FROM json_each(?)) ORDER BY created,id`

func (s *Store) AttemptPrincipals(ctx context.Context, workspace string, attempts ...string) ([]json.RawMessage, error) {
	if workspace == "" || len(attempts) == 0 {
		return nil, errors.New("ATTEMPT_PRINCIPAL_OWNER_REQUIRED")
	}
	for _, attempt := range attempts {
		if attempt == "" {
			return nil, errors.New("ATTEMPT_PRINCIPAL_OWNER_REQUIRED")
		}
	}
	raw, err := json.Marshal(attempts)
	if err != nil {
		return nil, err
	}
	return s.recoveryRows(ctx, attemptPrincipalsSQL, workspace, string(raw))
}

func (s *Store) recoveryRows(ctx context.Context, query string, args ...any) ([]json.RawMessage, error) {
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
