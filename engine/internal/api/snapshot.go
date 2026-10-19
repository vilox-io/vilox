package api

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
)

func (s *Server) allowedWorkspaces(ctx context.Context, p authz.Principal) ([]contracts.Workspace, error) {
	rows, e := s.Store.List(ctx, "workspace", "")
	if e != nil {
		return nil, e
	}
	out := []contracts.Workspace{}
	for _, raw := range rows {
		var w contracts.Workspace
		if e = json.Unmarshal(raw, &w); e != nil {
			return nil, e
		}
		if p.Has("view", w.WorkspaceID) {
			if p.Kind == "mcp" {
				mcp, _ := w.Policy["mcp"].(map[string]any)
				if mcp["view"] == false {
					continue
				}
			}
			out = append(out, w)
		}
	}
	return out, nil
}
func (s *Server) snapshot(ctx context.Context, p authz.Principal, workspace string) (any, error) {
	value, seq, e := s.Store.Snapshot(ctx, func(ctx context.Context) (any, error) {
		workspaces, e := s.allowedWorkspaces(ctx, p)
		if e != nil {
			return nil, e
		}
		devices, e := s.Store.List(ctx, "device", "")
		if e != nil {
			return nil, e
		}
		result := map[string]any{"schemaHash": contracts.SchemaHash, "preparations": []contracts.PreparationSummary{}, "testMode": s.TestMode, "workspaces": workspaces, "devices": devices, "manualHolds": []contracts.Hold{}, "runs": []any{}, "drafts": []any{}, "versions": []any{}, "sessions": []any{}}
		if workspace != "" {
			holds, err := s.manualSnapshotHolds(ctx, p, workspace, devices)
			if err != nil {
				return nil, err
			}
			result["manualHolds"] = holds
			rows, err := s.Store.List(ctx, "preparation", workspace)
			if err != nil {
				return nil, err
			}
			summaries := []contracts.PreparationSummary{}
			for _, raw := range rows {
				var record contracts.PreparationRecord
				if err = json.Unmarshal(raw, &record); err != nil {
					return nil, err
				}
				summaries = append(summaries, contracts.PreparationSummary{PreparationID: record.PreparationID, DeviceID: record.DeviceID, State: record.State, Steps: record.Steps})
			}
			result["preparations"] = summaries
			for field, kind := range map[string]string{"runs": "run", "drafts": "case_draft", "versions": "case_version", "sessions": "network_session"} {
				rows, e := s.Store.List(ctx, kind, workspace)
				if e != nil {
					return nil, e
				}
				result[field] = rows
			}
		}
		return result, nil
	})
	if e != nil {
		return nil, e
	}
	result := value.(map[string]any)
	result["asOf"] = seq
	return result, nil
}

// These are current ownership facts, not permission to acquire or renew a
// lease. Read them through the same snapshot transaction as devices and asOf.
func (s *Server) manualSnapshotHolds(ctx context.Context, principal authz.Principal, workspace string, devices []json.RawMessage) ([]contracts.Hold, error) {
	owned := []contracts.Hold{}
	if principal.ID == "" || !principal.Has("control.manual", workspace) {
		return owned, nil
	}
	current := map[string]string{}
	for _, raw := range devices {
		var device contracts.Device
		if err := json.Unmarshal(raw, &device); err != nil {
			return nil, err
		}
		current[device.DeviceID] = device.HoldID
	}
	rows, err := s.Store.List(ctx, "hold", workspace)
	if err != nil {
		return nil, err
	}
	for _, raw := range rows {
		var hold contracts.Hold
		if err := json.Unmarshal(raw, &hold); err != nil {
			return nil, err
		}
		if hold.HoldID == "" || hold.WorkspaceID != workspace || hold.OwnerKind != "manual" || hold.PrincipalID != principal.ID || current[hold.DeviceID] != hold.HoldID {
			continue
		}
		switch hold.State {
		case "active", "offline_hold", "needs_attention":
			owned = append(owned, hold)
		}
	}
	return owned, nil
}
