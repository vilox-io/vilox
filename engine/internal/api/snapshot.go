package api

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strconv"
)

func (s *Server) allowedWorkspaces(ctx context.Context, p authz.Principal, includeRetired ...bool) ([]contracts.Workspace, error) {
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
		if w.RetiredInto != "" && (len(includeRetired) == 0 || !includeRetired[0]) {
			continue
		}
		if p.Has("view", w.WorkspaceID) {
			if p.Kind == "mcp" || p.Kind == "program" {
				policy, _ := w.Policy[p.Kind].(map[string]any)
				if policy["view"] == false {
					continue
				}
			}
			out = append(out, w)
		}
	}
	return out, nil
}

type studioSnapshotRequest struct {
	IncludeRetired bool              `json:"includeRetired"`
	Collections    []string          `json:"collections"`
	KnownRevisions map[string]string `json:"knownRevisions"`
	Limit          int               `json:"limit"`
}

func (s *Server) snapshot(ctx context.Context, p authz.Principal, workspace string, request studioSnapshotRequest) (any, error) {
	if request.Limit == 0 {
		request.Limit = 50
	}
	if request.Limit < 1 || request.Limit > 100 {
		return nil, errors.New("STUDIO_PAGE_INVALID")
	}
	if request.Collections == nil {
		request.Collections = studioCollectionNames
	}
	wanted := map[string]bool{}
	for _, collection := range request.Collections {
		if studioCollections[collection] == "" || wanted[collection] {
			return nil, errors.New("STUDIO_COLLECTION_INVALID")
		}
		wanted[collection] = true
	}
	for collection, revision := range request.KnownRevisions {
		if studioCollections[collection] == "" || !studioRevision(revision) {
			return nil, errors.New("STUDIO_REVISION_INVALID")
		}
	}
	value, seq, err := s.Store.Snapshot(ctx, func(ctx context.Context) (any, error) {
		workspaces, err := s.allowedWorkspaces(ctx, p, request.IncludeRetired)
		if err != nil {
			return nil, err
		}
		devices, err := s.Store.List(ctx, "device", "")
		if err != nil {
			return nil, err
		}
		present := devices[:0]
		for _, raw := range devices {
			var device contracts.Device
			if err = contracts.DecodeJSON(raw, &device); err != nil {
				return nil, err
			}
			if device.Presence.Status == "present" {
				present = append(present, raw)
			}
		}
		devices = present
		candidates, err := s.Store.List(ctx, "discovery_candidate", "")
		if err != nil {
			return nil, err
		}
		occupancies, err := s.snapshotDeviceOccupancies(ctx, devices, workspaces)
		if err != nil {
			return nil, err
		}
		result := map[string]any{"schemaHash": contracts.SchemaHash, "workspaces": workspaces, "devices": devices, "deviceOccupancies": occupancies, "candidates": candidates, "manualHolds": []contracts.Hold{}, "preparations": []contracts.PreparationSummary{}}
		pages := map[string]any{}
		revisions := map[string]string{}
		result["pages"] = pages
		result["revisions"] = revisions
		if workspace == "" {
			if err := checkStudioLiveBudget(result); err != nil {
				return nil, err
			}
			return result, nil
		}
		holds, err := s.manualSnapshotHolds(ctx, p, workspace, devices)
		if err != nil {
			return nil, err
		}
		result["manualHolds"] = holds
		preparations := []contracts.PreparationSummary{}
		for _, raw := range devices {
			var device contracts.Device
			if err = contracts.DecodeJSON(raw, &device); err != nil {
				return nil, err
			}
			if device.PreparationID == "" {
				continue
			}
			var record contracts.PreparationRecord
			if _, err = s.Store.GetScoped(ctx, "preparation", device.PreparationID, workspace, &record); errors.Is(err, store.ErrNotFound) {
				continue
			} else if err != nil {
				return nil, err
			}
			if record.WorkspaceID != workspace {
				return nil, errors.New("PREPARATION_SNAPSHOT_IDENTITY_MISMATCH")
			}
			if record.DeviceID != device.DeviceID || record.PreparationID != device.PreparationID {
				return nil, errors.New("PREPARATION_SNAPSHOT_IDENTITY_MISMATCH")
			}
			preparations = append(preparations, contracts.PreparationSummary{PreparationID: record.PreparationID, DeviceID: record.DeviceID, State: record.State, Steps: record.Steps})
		}
		result["preparations"] = preparations
		if err := checkStudioLiveBudget(result); err != nil {
			return nil, err
		}
		for _, collection := range studioCollectionNames {
			revision, err := s.Store.StudioRevision(ctx, studioCollections[collection], workspace)
			if err != nil {
				return nil, err
			}
			current := strconv.FormatInt(revision, 10)
			revisions[collection] = current
			if !wanted[collection] {
				continue
			}
			if known, exists := request.KnownRevisions[collection]; exists && known == current {
				pages[collection] = map[string]any{"collection": collection, "revision": current, "unchanged": true}
				continue
			}
			page, err := s.studioCollectionPage(ctx, workspace, collection, current, nil, request.Limit)
			if err != nil {
				return nil, err
			}
			pages[collection] = page
		}
		return result, nil
	})
	if err != nil {
		return nil, err
	}
	result := value.(map[string]any)
	result["asOf"] = seq
	for _, raw := range result["pages"].(map[string]any) {
		raw.(map[string]any)["asOf"] = seq
	}
	return result, nil
}

// Occupancy is a view-only projection of each device's current hold. Read it
// in the same snapshot as devices and the authorized workspace names; it is not
// a manual-control grant and contains no principal or native-session identity.
func (s *Server) snapshotDeviceOccupancies(ctx context.Context, devices []json.RawMessage, workspaces []contracts.Workspace) ([]contracts.DeviceOccupancy, error) {
	visible := map[string]bool{}
	for _, workspace := range workspaces {
		visible[workspace.WorkspaceID] = true
	}
	out := []contracts.DeviceOccupancy{}
	for _, raw := range devices {
		var device contracts.Device
		if err := contracts.DecodeJSON(raw, &device); err != nil {
			return nil, err
		}
		if device.HoldID == "" {
			continue
		}
		var hold contracts.Hold
		if _, err := s.Store.Get(ctx, "hold", device.HoldID, &hold); errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		if !visible[hold.WorkspaceID] {
			continue
		}
		if hold.HoldID != device.HoldID || hold.DeviceID != device.DeviceID {
			return nil, errors.New("DEVICE_OCCUPANCY_SNAPSHOT_IDENTITY_MISMATCH")
		}
		if hold.State == "released" {
			continue
		}
		out = append(out, contracts.DeviceOccupancy{DeviceID: device.DeviceID, HoldID: hold.HoldID, WorkspaceID: hold.WorkspaceID, OwnerKind: hold.OwnerKind})
	}
	return out, nil
}

// Current device references bound the read independently of released history.
// Facts and principal/workspace checks use the same transaction as devices.
func (s *Server) manualSnapshotHolds(ctx context.Context, principal authz.Principal, workspace string, devices []json.RawMessage) ([]contracts.Hold, error) {
	owned := []contracts.Hold{}
	if principal.ID == "" || !principal.Has("control.manual", workspace) {
		return owned, nil
	}
	for _, raw := range devices {
		var device contracts.Device
		if err := contracts.DecodeJSON(raw, &device); err != nil {
			return nil, err
		}
		if device.HoldID == "" {
			continue
		}
		var hold contracts.Hold
		if _, err := s.Store.GetScoped(ctx, "hold", device.HoldID, workspace, &hold); errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		if hold.HoldID != device.HoldID || hold.DeviceID != device.DeviceID || hold.WorkspaceID != workspace {
			return nil, errors.New("HOLD_SNAPSHOT_IDENTITY_MISMATCH")
		}
		if hold.OwnerKind != "manual" || hold.PrincipalID != principal.ID {
			continue
		}
		switch hold.State {
		case "active", "offline_hold", "needs_attention":
			owned = append(owned, hold)
		}
	}
	return owned, nil
}

// At most 8 MiB of live facts plus four 8 MiB history pages fits below the
// existing 64 MiB RPC response limit. Pages count already-encoded body bytes;
// only this bounded, current-facts section needs a separate encoded-size check.
func checkStudioLiveBudget(value map[string]any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	// Revisions/asOf and the outer RPC metadata are added after this check.
	if len(encoded)+4096 > 8<<20 {
		return errors.New("STUDIO_SNAPSHOT_LIVE_TOO_LARGE")
	}
	return nil
}
