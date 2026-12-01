package store

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

type WorkerRecoverySource struct {
	Workspace string
	Closure   contracts.ResourceClosure
	Revision  int64
}

// Startup observes every worker closure that has not been closed. It does not
// depend on a proof reference to decide whether a prior process is settled.
const workerRecoveryPredicate = `kind='closure' AND json_extract(body,'$.kind') IN ('worker_process','worker_context')
 AND coalesce(json_extract(body,'$.status'),'')!='closed'`

const workerSourcesForRecoverySQL = `SELECT workspace,body,revision FROM docs
 WHERE ` + workerRecoveryPredicate + ` ORDER BY created,id`

// Return the original scope and revision with each unsettled local process.
// Startup must not load sealed worker history or borrow a UI inventory limit.
func (s *Store) WorkerSourcesForRecovery(ctx context.Context) ([]WorkerRecoverySource, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, workerSourcesForRecoverySQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkerRecoverySource{}
	for rows.Next() {
		var source WorkerRecoverySource
		var raw []byte
		if err := rows.Scan(&source.Workspace, &raw, &source.Revision); err != nil {
			return nil, err
		}
		if err := contracts.DecodeJSON(raw, &source.Closure); err != nil {
			return nil, err
		}
		out = append(out, source)
	}
	return out, rows.Err()
}

const recoveryClosurePredicate = `kind='closure' AND coalesce(json_extract(body,'$.status'),'')!='closed' AND
 NOT (coalesce(json_extract(body,'$.status'),'')='superseded' AND coalesce(json_extract(body,'$.proofRef'),'')!='')`

// These receipts preserve external business outcomes, not local execution
// authority. Excluding them from display/workspace retirement never settles or
// deletes the receipt; active owners and critical resources still block.
const historicalExternalOutcomePredicate = `r.kind='closure'
 AND json_extract(r.body,'$.kind') IN ('fixture','backend_effect','backend_result')
 AND json_type(r.body,'$.critical')='false'`

// Damaged unrelated principals remain outside credential lookups, just as in
// the exact token index. An attempt principal is selected regardless of role.
const recoveryPrincipalPredicate = `kind='principal' AND CASE WHEN json_valid(body) THEN
 coalesce(json_extract(body,'$.revoked'),0)=0 AND coalesce(json_extract(body,'$.attemptId'),'')!='' ELSE 0 END`

// These indexes contain only projections of the canonical documents. They do
// not introduce a recovery owner or rewrite historical state during startup.
func (s *Store) installRecoveryIndexes(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS docs_recovery_worker ON docs(kind,created,id) WHERE `+workerRecoveryPredicate+`;
CREATE INDEX IF NOT EXISTS docs_recovery_closure ON docs(workspace,json_extract(body,'$.ownerId'),created,id) WHERE `+recoveryClosurePredicate+`;
CREATE INDEX IF NOT EXISTS docs_recovery_principal ON docs(workspace,json_extract(body,'$.attemptId'),created,id) WHERE `+recoveryPrincipalPredicate+`;`)
	if err != nil {
		return err
	}
	return s.installNetworkRecoveryIndexes(ctx)
}

const pendingRecoveryClosuresSQL = `SELECT body FROM docs INDEXED BY docs_recovery_closure
 WHERE ` + recoveryClosurePredicate + ` AND workspace=?
 AND json_extract(body,'$.ownerId') IN (SELECT value FROM json_each(?)) ORDER BY created,id`

func (s *Store) PendingRecoveryClosures(ctx context.Context, workspace string, owners ...string) ([]json.RawMessage, error) {
	if workspace == "" || len(owners) == 0 {
		return nil, errors.New("RECOVERY_RESOURCE_OWNER_REQUIRED")
	}
	for _, owner := range owners {
		if owner == "" {
			return nil, errors.New("RECOVERY_RESOURCE_OWNER_REQUIRED")
		}
	}
	raw, err := json.Marshal(owners)
	if err != nil {
		return nil, err
	}
	return s.recoveryRows(ctx, pendingRecoveryClosuresSQL, workspace, string(raw))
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
