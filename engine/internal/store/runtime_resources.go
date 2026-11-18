package store

import (
	"context"
	"database/sql"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

type RuntimeResource struct{ Kind, ID, Workspace string }

const activeRuntimePredicate = `(kind='run' AND coalesce(json_extract(body,'$.sealedAt'),'')='') OR
 (kind='hold' AND coalesce(json_extract(body,'$.state'),'')!='released') OR
 (kind='network_session' AND coalesce(json_extract(body,'$.state'),'') NOT IN ('ended','paused')) OR
 (kind='closure' AND json_extract(body,'$.critical')=1 AND
   NOT (coalesce(json_extract(body,'$.status'),'')='closed' OR (coalesce(json_extract(body,'$.status'),'')='superseded' AND coalesce(json_extract(body,'$.proofRef'),'')!='')))`

func (s *Store) installRuntimeIndexes(ctx context.Context) error {
	const definition = "CREATE INDEX docs_runtime_active ON docs(kind,id,workspace) WHERE " + activeRuntimePredicate
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current string
	err = tx.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type='index' AND name='docs_runtime_active'").Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// This is a derived index of canonical documents. Rebuild only when its
	// definition changes; IF NOT EXISTS would silently retain an obsolete
	// predicate, while unconditional recreation would scan history every boot.
	if current != definition {
		if _, err = tx.ExecContext(ctx, "DROP INDEX IF EXISTS docs_runtime_active"); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, definition); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const controlledDevicesQuery = `SELECT d.body FROM
 (SELECT id,body FROM docs INDEXED BY docs_runtime_active WHERE (` + activeRuntimePredicate + `)
 AND kind='hold' AND json_extract(body,'$.ownerKind') IN ('manual','run')) h
 JOIN docs d ON d.kind='device' AND d.id=json_extract(h.body,'$.deviceId')
 AND json_extract(d.body,'$.holdId')=h.id`

func (s *Store) HasLiveDeviceHolds(ctx context.Context) (bool, error) {
	var active bool
	err := s.reader(ctx).QueryRowContext(ctx, `SELECT EXISTS(`+controlledDevicesQuery+`)`).Scan(&active)
	return active, err
}

// HasUnsealedRuns is an exhaustive existence check, independent of the bounded
// resource listing. Recovery obligations must never hide an unfinished run.
func (s *Store) HasUnsealedRuns(ctx context.Context) (bool, error) {
	var active bool
	err := s.reader(ctx).QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM docs INDEXED BY docs_runtime_active WHERE (`+activeRuntimePredicate+`) AND kind='run')`).Scan(&active)
	return active, err
}

// A parked queue must remain in the live inventory for startup recovery, but
// it does not own an execution to drain. Scan every unsealed record; do not use
// the bounded public resource inventory as a shutdown gate.
func (s *Store) HasUnparkedRuns(ctx context.Context) (bool, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT id,workspace,body FROM docs INDEXED BY docs_runtime_active WHERE (`+activeRuntimePredicate+`) AND kind='run'`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, workspace string
		var raw json.RawMessage
		if err := rows.Scan(&id, &workspace, &raw); err != nil {
			return false, err
		}
		var run contracts.Run
		if contracts.Validate("Run", raw) != nil || contracts.DecodeJSON(raw, &run) != nil ||
			run.RunID != id || run.WorkspaceID != workspace || !contracts.RunParkedForEngineStop(run) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// ControlledDevices follows current ownership through the live-hold index.
// Released history, App management and stale owners never activate observers.
func (s *Store) ControlledDevices(ctx context.Context) ([]contracts.Device, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, controlledDevicesQuery+` ORDER BY d.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	devices := []contracts.Device{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var device contracts.Device
		if err := contracts.DecodeJSON(raw, &device); err != nil {
			return nil, err
		}
		devices = append(devices, device)
	}
	return devices, rows.Err()
}

// Expiry maintenance visits only live manual owners. Released history and
// unknown owners already awaiting an explicit recovery are not sweep work.
func (s *Store) ManualHoldsForSweep(ctx context.Context) ([]json.RawMessage, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM docs INDEXED BY docs_runtime_active WHERE (`+activeRuntimePredicate+`) AND kind='hold' AND json_extract(body,'$.ownerKind')='manual' AND COALESCE(json_extract(body,'$.state'),'')!='needs_attention' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(raw))
	}
	return out, rows.Err()
}

// LiveRuntimeResources reads only unsettled lifecycle rows. Unknown input alone
// is historical; its still-live hold/source/closure remains a separate blocker.
func (s *Store) LiveRuntimeResources(ctx context.Context) ([]RuntimeResource, error) {
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT kind,id,workspace FROM docs INDEXED BY docs_runtime_active WHERE `+activeRuntimePredicate+` ORDER BY kind,id LIMIT 1001`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	resources := []RuntimeResource{}
	for rows.Next() {
		var r RuntimeResource
		if err = rows.Scan(&r.Kind, &r.ID, &r.Workspace); err != nil {
			return nil, err
		}
		resources = append(resources, r)
	}
	return resources, rows.Err()
}
