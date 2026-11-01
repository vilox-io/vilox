package api

import (
	"context"
	"encoding/json"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/evidence"
)

type mcpCleanupError struct {
	Kind       string `json:"kind"`
	ResourceID string `json:"resourceId,omitempty"`
	Code       string `json:"code"`
}
type mcpCloseResult struct {
	Revoked             bool              `json:"revoked"`
	RemainingHoldIDs    []string          `json:"remainingHoldIds"`
	RemainingSessionIDs []string          `json:"remainingSessionIds"`
	CleanupErrors       []mcpCleanupError `json:"cleanupErrors"`
}

func (s *Server) closeMCP(ctx context.Context, p authz.Principal) (mcpCloseResult, error) {
	result := mcpCloseResult{RemainingHoldIDs: []string{}, RemainingSessionIDs: []string{}, CleanupErrors: []mcpCleanupError{}}
	if err := s.Auth.CloseMCP(ctx, p); err != nil {
		return result, err
	}
	result.Revoked = true
	failure := func(kind, id string, err error) {
		code := errs.CodeOf(err)
		if code == "" {
			code = "MCP_RESOURCE_CLEANUP_FAILED"
		}
		result.CleanupErrors = append(result.CleanupErrors, mcpCleanupError{kind, id, code})
	}
	if err := s.Auth.DrainMCPRequests(ctx, p); err != nil {
		failure("admission", p.ID, err)
		return result, nil
	}
	if s.DecodeStreams != nil {
		if err := s.DecodeStreams.CloseOwned(ctx, p.ID); err != nil {
			failure("network_decode_stream", p.ID, err)
		}
	}
	holds, err := s.Store.List(ctx, "hold", "")
	if err != nil {
		failure("hold", "", err)
	}
	for _, raw := range holds {
		if !mcpResourceOwned(raw, "principalId", p.ID) {
			continue
		}
		var h contracts.Hold
		if err := json.Unmarshal(raw, &h); err != nil {
			failure("hold", "", err)
			continue
		}
		if h.OwnerKind != "manual" || h.State == "released" {
			continue
		}
		stopErr := s.Authority.StopManual(ctx, h.WorkspaceID, h.DeviceID, h.HoldID, p.ID)
		var sdkErr error
		if s.SDK != nil {
			sdkErr = s.SDK.CloseHold(ctx, h.WorkspaceID, h.HoldID)
		}
		webErr := s.Authority.CloseWebDevice(ctx, h.WorkspaceID, h.OwnerID, h.DeviceID)
		if stopErr != nil {
			failure("hold", h.HoldID, stopErr)
		}
		if webErr != nil {
			failure("hold", h.HoldID, webErr)
		}
		if sdkErr != nil {
			failure("app_sdk", h.HoldID, sdkErr)
		}
		if stopErr != nil || webErr != nil || sdkErr != nil {
			result.RemainingHoldIDs = append(result.RemainingHoldIDs, h.HoldID)
			continue
		}
		if err := s.Authority.Release(ctx, h.WorkspaceID, h.HoldID); err != nil {
			failure("hold", h.HoldID, err)
			result.RemainingHoldIDs = append(result.RemainingHoldIDs, h.HoldID)
		}
	}
	sessions, err := s.Store.List(ctx, "network_session", "")
	if err != nil {
		failure("network_session", "", err)
	}
	for _, raw := range sessions {
		if !mcpResourceOwned(raw, "principalId", p.ID) {
			continue
		}
		var session contracts.NetworkSession
		if err := json.Unmarshal(raw, &session); err != nil {
			failure("network_session", "", err)
			continue
		}
		if session.State == "ended" {
			continue
		}
		if err := s.Net.CloseSession(ctx, session.WorkspaceID, session.SessionID); err != nil {
			failure("network_session", session.SessionID, err)
			result.RemainingSessionIDs = append(result.RemainingSessionIDs, session.SessionID)
		}
	}
	views, err := s.Store.List(ctx, "view_lease", "")
	if err != nil {
		failure("report_view", "", err)
	}
	for _, raw := range views {
		if !mcpResourceOwned(raw, "principal", p.ID) {
			continue
		}
		var view evidence.ViewLease
		if err := json.Unmarshal(raw, &view); err != nil {
			failure("report_view", "", err)
			continue
		}
		if _, err := s.Evidence.RenewView(ctx, view.Workspace, p.ID, view.LeaseID, true); err != nil {
			failure("report_view", view.LeaseID, err)
		}
	}
	archives, err := s.Store.List(ctx, "report_archive", "")
	if err != nil {
		failure("report_archive", "", err)
	}
	for _, raw := range archives {
		if !mcpResourceOwned(raw, "principalId", p.ID) {
			continue
		}
		var archive struct {
			Principal string                  `json:"principalId"`
			Workspace string                  `json:"workspaceId"`
			Archive   contracts.ReportArchive `json:"archive"`
		}
		if err := json.Unmarshal(raw, &archive); err != nil {
			failure("report_archive", "", err)
			continue
		}
		if err := s.Evidence.CloseArchive(ctx, archive.Workspace, p.ID, archive.Archive.ArchiveID); err != nil {
			failure("report_archive", archive.Archive.ArchiveID, err)
		}
	}

	return result, nil
}

// Read ownership before decoding a payload from another connection. A malformed
// historical resource belonging to someone else cannot block this self-close.
func mcpResourceOwned(raw json.RawMessage, field, principal string) bool {
	var record map[string]json.RawMessage
	if json.Unmarshal(raw, &record) != nil {
		return false
	}
	var owner string
	return json.Unmarshal(record[field], &owner) == nil && owner == principal
}
