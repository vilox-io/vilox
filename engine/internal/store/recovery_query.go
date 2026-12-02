package store

import (
	"context"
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
