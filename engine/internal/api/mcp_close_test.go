package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
)

func closeRequest(t *testing.T, s *Server, token string) mcpCloseResult {
	t.Helper()
	status, response := request(t, s, token, "auth.closeMcp", "", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("close")), map[string]any{})
	if status != 200 || response.Error.Code != "" {
		t.Fatal(status, response.Error)
	}
	raw, _ := json.Marshal(response.Result)
	var result mcpCloseResult
	if json.Unmarshal(raw, &result) != nil {
		t.Fatal(string(raw))
	}
	return result
}
func TestMCPSelfCloseReleasesOnlyItsActualManualAndNetworkResourcesAfterPolicyRevocation(t *testing.T) {
	s, _, p, d := executionResetFixture(t)
	ctx := context.Background()
	s.Net = netplane.New(s.Store, s.Evidence)
	t.Cleanup(func() { _ = s.Net.Close() })
	token := authz.Token()
	own := authz.Principal{ID: "closing-session", Kind: "mcp", Scopes: []string{"view"}, Workspaces: []string{"w"}, TokenHash: authz.Hash(token)}
	if err := s.Store.Put(ctx, "principal", own.ID, "w", own); err != nil {
		t.Fatal(err)
	}

	h, err := s.Authority.Acquire(ctx, "w", d.DeviceID, own.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []contracts.Hold{{HoldID: "foreign", WorkspaceID: "w", DeviceID: "foreign-device", OwnerKind: "manual", PrincipalID: "different-session", State: "active"}, {HoldID: "run-owner", WorkspaceID: "w", DeviceID: "run-device", OwnerKind: "run", PrincipalID: own.ID, State: "active"}} {
		if err := s.Store.Put(ctx, "hold", h.HoldID, "w", h); err != nil {
			t.Fatal(err)
		}
	}
	owned, err := s.Net.Open(ctx, contracts.NetworkSession{WorkspaceID: "w", Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: own.ID}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.Net.Open(ctx, contracts.NetworkSession{WorkspaceID: "w", Owner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: "different-session"}, Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := s.Net.Open(ctx, contracts.NetworkSession{WorkspaceID: "w", Address: "127.0.0.1:0", SourceAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	var w contracts.Workspace
	if _, err := s.Store.Get(ctx, "workspace", "w", &w); err != nil {
		t.Fatal(err)
	}
	w.Policy = map[string]any{"mcp": map[string]any{"view": false}}
	if err := s.Store.Put(ctx, "workspace", "w", "w", w); err != nil {
		t.Fatal(err)
	}
	result := closeRequest(t, s, token)
	if !result.Revoked || len(result.CleanupErrors) > 0 || len(result.RemainingHoldIDs) > 0 || len(result.RemainingSessionIDs) > 0 {
		t.Fatal(result)
	}
	saved, err := s.Authority.Hold(ctx, h.HoldID, "w")
	if err != nil || saved.State != "released" || p.stops.Load() != 1 {
		t.Fatal(saved, err, p.stops.Load())
	}
	for _, id := range []string{"foreign", "run-owner"} {
		var saved contracts.Hold
		if _, err := s.Store.Get(ctx, "hold", id, &saved); err != nil || saved.State != "active" {
			t.Fatal(saved, err)
		}
	}
	for id, want := range map[string]string{owned.SessionID: "ended", foreign.SessionID: "active", legacy.SessionID: "active"} {
		var session contracts.NetworkSession
		if _, err := s.Store.Get(ctx, "network_session", id, &session); err != nil || session.State != want {
			t.Fatal(session, err, want)
		}
	}
	if _, err := s.Auth.Authenticate(ctx, "Bearer "+token); err == nil {
		t.Fatal("closed credential still works")
	}
}
func TestMCPSelfClosePreservesUnknownManualInputAndBorrowedCapture(t *testing.T) {
	s, _, _, d := executionResetFixture(t)
	ctx := context.Background()
	s.Net = netplane.New(s.Store, s.Evidence)
	t.Cleanup(func() { _ = s.Net.Close() })
	token := authz.Token()
	own := authz.Principal{ID: "uncertain-session", Kind: "mcp", Scopes: []string{"view"}, Workspaces: []string{"w"}, TokenHash: authz.Hash(token)}
	if err := s.Store.Put(ctx, "principal", own.ID, "w", own); err != nil {
		t.Fatal(err)
	}

	h, err := s.Authority.Acquire(ctx, "w", d.DeviceID, own.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	input := contracts.NativeInput{InputID: "unknown", DeviceID: d.DeviceID, OwnerID: h.OwnerID, Settlement: "interrupted", CertaintyMode: "verified_tool_receipt", SessionID: d.SessionID, Epoch: d.Epoch}
	if err := s.Store.Put(ctx, "input", input.InputID, "w", input); err != nil {
		t.Fatal(err)
	}
	session := contracts.NetworkSession{SessionID: "borrowed", WorkspaceID: "w", State: "paused", Owner: contracts.NetworkSessionOwner{Kind: "run", RunID: "existing-run"}, Handover: contracts.NetworkSessionHandover{ManualOwner: contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: own.ID}}}
	if err := s.Store.Put(ctx, "network_session", session.SessionID, "w", session); err != nil {
		t.Fatal(err)
	}
	result := closeRequest(t, s, token)
	if !result.Revoked || len(result.RemainingHoldIDs) != 1 || result.RemainingHoldIDs[0] != h.HoldID || len(result.RemainingSessionIDs) != 1 || result.RemainingSessionIDs[0] != session.SessionID || len(result.CleanupErrors) < 2 {
		t.Fatal(result)
	}
	saved, err := s.Authority.Hold(ctx, h.HoldID, "w")
	if err != nil || saved.State == "released" {
		t.Fatal(saved, err)
	}
	var actual contracts.NativeInput
	if _, err := s.Store.Get(ctx, "input", input.InputID, &actual); err != nil || actual.Settlement != "interrupted" {
		t.Fatal(actual, err)
	}
}
func TestMCPSelfCloseIsUnavailableToBootstrapProgramsAndHumanClients(t *testing.T) {
	for _, kind := range []string{"mcp-bootstrap", "program", "desktop"} {
		t.Run(kind, func(t *testing.T) {
			s, _ := testAPI(t)
			token, err := s.Auth.Client(context.Background(), kind+"-closing", kind, []string{"view"})
			if err != nil {
				t.Fatal(err)
			}
			status, response := request(t, s, token, "auth.closeMcp", "", fmt.Sprintf("%d:%s", time.Now().UnixMilli(), store.ID("close")), map[string]any{})
			if status != 403 || response.Error.Code != "FORBIDDEN" {
				t.Fatal(status, response.Error)
			}
			var p authz.Principal
			if _, err := s.Store.Get(context.Background(), "principal", kind+"-closing", &p); err != nil || p.Revoked {
				t.Fatal(p, err)
			}
		})
	}
}
