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

func activeRuntimeHoldsFromRecords(rows []memoryRecord, workspace string) []runtimeHold {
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

// LiveRuntimeResources reads only unsettled lifecycle rows. Unknown input alone
// is historical; a live hold remains a separate blocker.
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
