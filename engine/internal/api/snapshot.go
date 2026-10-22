package api

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

func (s *Server) allowedWorkspaces(ctx context.Context, p authz.Principal) ([]contracts.Workspace, error) {
	rows, e := s.Store.List(ctx, "workspace", "")
	if e != nil {
		return nil, e
	}
	out := []contracts.Workspace{}
	for _, raw := range rows {
		var w contracts.Workspace
		if e = contracts.DecodeJSON(raw, &w); e != nil {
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
func (s *Server) snapshot(ctx context.Context, p authz.Principal, workspace, view string) (any, error) {
	if view == "" {
		view = "full"
	}
	if view != "full" && view != "live" {
		return nil, errors.New("STUDIO_SNAPSHOT_VIEW_INVALID")
	}
	value, seq, e := s.Store.Snapshot(ctx, func(ctx context.Context) (any, error) {
		workspaces, e := s.allowedWorkspaces(ctx, p)
		if e != nil {
			return nil, e
		}
		devices, e := s.Store.List(ctx, "device", "")
		if e != nil {
			return nil, e
		}
		result := map[string]any{"schemaHash": contracts.SchemaHash, "preparations": []contracts.PreparationSummary{}, "workspaces": workspaces, "devices": devices, "manualHolds": []contracts.Hold{}}
		if view == "full" {
			for _, field := range []string{"runs", "drafts", "versions", "sessions"} {
				result[field] = []any{}
			}
		}
		candidates, err := s.Store.List(ctx, "discovery_candidate", "")
		if err != nil {
			return nil, err
		}
		result["candidates"] = candidates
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
				if err = contracts.DecodeJSON(raw, &record); err != nil {
					return nil, err
				}
				summaries = append(summaries, contracts.PreparationSummary{PreparationID: record.PreparationID, DeviceID: record.DeviceID, State: record.State, Steps: record.Steps})
			}
			result["preparations"] = summaries
			// A device heartbeat needs current ownership facts from this one
			// transaction, not every historical run or authored case payload.
			if view == "live" {
				return result, nil
			}
			for field, kind := range map[string]string{"runs": "run", "drafts": "case_draft", "versions": "case_version", "sessions": "network_session"} {
				rows, e := s.Store.List(ctx, kind, workspace)
				if e != nil {
					return nil, e
				}
				if kind == "network_session" {
					for index, raw := range rows {
						var session contracts.NetworkSession
						if err := contracts.DecodeJSON(raw, &session); err != nil {
							return nil, err
						}
						rows[index], e = json.Marshal(networkSessionView(p, workspace, session))
						if e != nil {
							return nil, e
						}
					}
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

// Status needs binding and lifecycle facts, never captured Cookie/Token values
// embedded in authored Mock rules. Raw editing remains in the existing human
// Desktop/CLI scope; no new policy or approval flow is introduced.
func networkSessionView(principal authz.Principal, workspace string, session contracts.NetworkSession) contracts.NetworkSession {
	if principal.Require("evidence.raw", workspace, true) != nil {
		session.Rules = []contracts.NetworkRule{}
		session.RulesOmitted = true
	}
	return session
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
		if err := contracts.DecodeJSON(raw, &device); err != nil {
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
		if err := contracts.DecodeJSON(raw, &hold); err != nil {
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
