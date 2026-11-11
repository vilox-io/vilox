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

// A status label without its original retirement proof still owns recovery.
// This differs from the generic run-resource predicate below.
const workerRecoveryPredicate = `kind='closure' AND json_extract(body,'$.kind') IN ('worker_process','worker_context')
 AND NOT (coalesce(json_extract(body,'$.status'),'') IN ('closed','superseded')
 AND coalesce(json_extract(body,'$.proofRef'),'')!='')`

const workerSourcesForRecoverySQL = `SELECT workspace,body,revision FROM docs INDEXED BY docs_recovery_worker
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

const runsForRecoverySQL = `WITH owners(workspace,scope,owner) AS (
 SELECT workspace,json_extract(body,'$.ownerScope'),json_extract(body,'$.ownerId')
 FROM docs INDEXED BY docs_recovery_closure WHERE ` + recoveryClosurePredicate + `
 UNION
 SELECT workspace,'attempt',json_extract(body,'$.attemptId')
 FROM docs INDEXED BY docs_recovery_principal WHERE ` + recoveryPrincipalPredicate + `
 UNION
 SELECT workspace,'run',json_extract(body,'$.ownerId')
 FROM docs INDEXED BY docs_runtime_active WHERE (` + activeRuntimePredicate + `)
 AND kind='hold' AND json_extract(body,'$.ownerKind')='run'
), candidates(workspace,id) AS (
 SELECT workspace,id FROM docs INDEXED BY docs_runtime_active
 WHERE (` + activeRuntimePredicate + `) AND kind='run'
 UNION
 SELECT workspace,owner FROM owners WHERE scope='run'
 UNION
 SELECT o.workspace,json_extract(a.body,'$.runId') FROM owners o
 JOIN docs a ON a.kind='attempt' AND a.id=o.owner AND a.workspace=o.workspace
 WHERE o.scope='attempt'
 UNION
 SELECT r.workspace,r.id FROM docs r WHERE r.kind='run' AND NOT EXISTS (
   SELECT 1 FROM docs report WHERE report.kind='report' AND report.id=r.id AND report.workspace=r.workspace
 )
)
SELECT r.id,r.workspace,r.body FROM candidates c JOIN docs r ON r.kind='run' AND r.id=c.id AND r.workspace=c.workspace
ORDER BY r.created,r.id`

// RunsForRecovery includes sealed runs with live owners or a missing report.
// The missing-report anti-join visits run keys once; it never loads every
// historical run body or repeats a workspace-wide resource scan per owner.
// This exhaustive recovery query has no UI inventory limit.
type RunRecoveryDocument struct {
	ID        string
	Workspace string
	Body      json.RawMessage
}

func (s *Store) RunsForRecovery(ctx context.Context) ([]RunRecoveryDocument, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, runsForRecoverySQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []RunRecoveryDocument{}
	for rows.Next() {
		var document RunRecoveryDocument
		if err := rows.Scan(&document.ID, &document.Workspace, &document.Body); err != nil {
			return nil, err
		}
		result = append(result, document)
	}
	return result, rows.Err()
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
