package store

import (
	"context"
	"database/sql"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
	"sort"
)

type RuntimeResource struct{ Kind, ID, Workspace string }

const activeRuntimePredicate = `(kind='run' AND coalesce(json_extract(body,'$.sealedAt'),'')='') OR
 (kind='network_session' AND coalesce(json_extract(body,'$.state'),'') NOT IN ('ended','paused'))`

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

type runtimeHold struct {
	ID        string
	Workspace string
	Body      json.RawMessage
	Value     contracts.Hold
	RunID     string
}

func decodeRuntimeHold(id, workspace string, body json.RawMessage) runtimeHold {
	var value struct {
		contracts.Hold
		RunID string `json:"runId"`
	}
	_ = contracts.DecodeJSON(body, &value)
	if id == "" {
		id = value.HoldID
	}
	if workspace == "" {
		workspace = value.WorkspaceID
	}
	return runtimeHold{ID: id, Workspace: workspace, Body: body, Value: value.Hold, RunID: value.RunID}
}

func activeRuntimeHoldsFromBodies(bodies []json.RawMessage) []runtimeHold {
	holds := make([]runtimeHold, 0, len(bodies))
	for _, body := range bodies {
		hold := decodeRuntimeHold("", "", body)
		if hold.Value.State == "active" {
			holds = append(holds, hold)
		}
	}
	return holds
}

func activeRuntimeHoldsFromRecords(rows []closureRecord, workspace string) []runtimeHold {
	holds := []runtimeHold{}
	for _, row := range rows {
		if row.kind != "hold" || workspace != "" && row.workspace != workspace {
			continue
		}
		hold := decodeRuntimeHold(row.ID, row.workspace, row.body)
		if hold.Value.State == "active" {
			holds = append(holds, hold)
		}
	}
	return holds
}

func (s *Store) activeRuntimeHolds(workspace string) []runtimeHold {
	return activeRuntimeHoldsFromBodies(s.listMemory("hold", workspace, nil))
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
			run.WorkspaceID != workspace || !contracts.RunParkedForEngineStop(run) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// ControlledDevices joins active memory holds to durable device documents.
// Released history, App management and stale owners never activate observers.
func (s *Store) ControlledDevices(ctx context.Context) ([]contracts.Device, error) {
	active := map[string]bool{}
	for _, hold := range s.activeRuntimeHolds("") {
		if hold.Value.OwnerKind == "manual" || hold.Value.OwnerKind == "run" {
			active[hold.Value.HoldID] = true
		}
	}
	if len(active) == 0 {
		return []contracts.Device{}, nil
	}
	rows, err := s.reader(ctx).QueryContext(ctx, `SELECT body FROM docs WHERE kind='device' ORDER BY id`)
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
		if active[device.HoldID] {
			devices = append(devices, device)
		}
	}
	return devices, rows.Err()
}

// Expiry maintenance visits only active manual owners.
func (s *Store) ManualHoldsForSweep(ctx context.Context) ([]json.RawMessage, error) {
	holds := make([]runtimeHold, 0)
	for _, hold := range s.activeRuntimeHolds("") {
		if hold.Value.OwnerKind == "manual" {
			holds = append(holds, hold)
		}
	}
	sort.Slice(holds, func(i, j int) bool { return holds[i].ID < holds[j].ID })
	out := []json.RawMessage{}
	for _, hold := range holds {
		out = append(out, hold.Body)
	}
	return out, nil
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
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, hold := range s.activeRuntimeHolds("") {
		resources = append(resources, RuntimeResource{Kind: "hold", ID: hold.ID, Workspace: hold.Workspace})
	}
	for _, closure := range s.activeClosures("") {
		resources = append(resources, RuntimeResource{Kind: "closure", ID: closure.ID, Workspace: closure.workspace})
	}
	sort.Slice(resources, func(i, j int) bool {
		if resources[i].Kind != resources[j].Kind {
			return resources[i].Kind < resources[j].Kind
		}
		return resources[i].ID < resources[j].ID
	})
	if len(resources) > 1001 {
		resources = resources[:1001]
	}
	return resources, nil
}
