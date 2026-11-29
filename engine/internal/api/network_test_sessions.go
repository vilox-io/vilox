package api

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
)

// The external projection is the generated contract type; there is no second
// API-local shape. Lifecycle state, CA, wireless and recovery are computed by
// netplane.ComputeNetworkTestLifecycle on every read.
type networkTestSessionState = contracts.NetworkTestCapabilityState
type networkTestSession = contracts.NetworkTestSession

func (s *Server) networkTestSessions(ctx context.Context, workspace string, params map[string]any) ([]networkTestSession, error) {
	deviceID, definitionHash, appID := str(params, "deviceId"), str(params, "definitionHash"), str(params, "appId")
	sessions, err := s.Net.Sessions(ctx, workspace)
	if err != nil {
		return nil, err
	}
	out := []networkTestSession{}
	for _, session := range sessions {
		// Every non-ended Session is listed, including carrier_lost, rebinding
		// and cut_pending ones: after an Engine restart or a lost carrier the
		// caller must still see the one Session that owns the device.
		if session.WorkspaceID != workspace || session.DeviceID == "" || session.State == "ended" ||
			deviceID != "" && session.DeviceID != deviceID {
			continue
		}
		projected, err := s.projectNetworkTestSession(ctx, workspace, session, definitionHash, appID)
		if err != nil {
			return nil, err
		}
		out = append(out, projected)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionRef < out[j].SessionRef })
	return out, nil
}

// projectNetworkTestSession is the one readiness projection shared by the list
// and the start facade, so both report the same current facts.
func (s *Server) projectNetworkTestSession(ctx context.Context, workspace string, session netplane.Session, definitionHash, appID string) (networkTestSession, error) {
	projected := networkTestSession{SessionRef: session.SessionID, Revision: session.Generation, DeviceID: session.DeviceID}
	// Same lifecycle entry as Run admission: device facts plus the live
	// transport of this Engine process (an Engine restart is carrier_lost).
	lifecycle, device, deviceFound, err := s.Net.NetworkTestLifecycle(ctx, session)
	if err != nil {
		return projected, err
	}
	if lifecycle.State == "borrowed" {
		live, err := s.networkTestSessionEligible(ctx, workspace, session)
		if err != nil {
			return projected, err
		}
		if !live {
			// The borrowing Run is sealed or gone: the Session is not usable
			// until its own Cut completes; it is not silently handed back.
			lifecycle.State, lifecycle.Code = "cut_pending", "NETWORK_SESSION_RUN_OWNER_SEALED"
		}
	}
	projected.State = lifecycle.State
	projected.Recovery = lifecycle.Recovery
	projected.Ca = netplane.NetworkTestCA(session)
	projected.Wireless = netplane.NetworkTestWireless(device, deviceFound)
	authorization, err := netplane.NetworkTestAuthorization(session)
	if err != nil {
		return projected, err
	}
	if authorization != nil {
		projected.Authorization = *authorization
	}
	if projected.Device, err = s.networkTestDeviceState(ctx, session); err != nil {
		return projected, err
	}
	if projected.Network, err = s.networkTestNetworkState(ctx, workspace, session, definitionHash, appID); err != nil {
		return projected, err
	}
	// Network readiness never contradicts the lifecycle: only ready/borrowed
	// admit input, so every other state reports its own code.
	if !lifecycle.Admits() {
		code := lifecycle.Code
		if code == "" {
			code = "NETWORK_TEST_SESSION_" + strings.ToUpper(lifecycle.State)
		}
		projected.Network = networkTestSessionState{State: "not_ready", Code: code}
	}
	projected.Mock, err = s.networkTestMockState(ctx, workspace, session)
	return projected, err
}

// A Run lends its Session to one attempt at a time, so the Session is paused
// between cases even though the Run-owned network environment is still alive.
// Manual Sessions have no such borrower and must remain active.
func (s *Server) networkTestSessionEligible(ctx context.Context, workspace string, session netplane.Session) (bool, error) {
	if session.State == "active" {
		return true, nil
	}
	if session.State != "paused" || session.Owner.Kind != "run" || session.Owner.RunID == "" {
		return false, nil
	}
	var run contracts.Run
	if _, err := s.Net.DB.GetInWorkspace(ctx, "run", session.Owner.RunID, workspace, &run); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return run.RunID == session.Owner.RunID && run.WorkspaceID == workspace &&
		run.DefinitionHash == session.Owner.DefinitionHash &&
		(run.Lifecycle == "queued" || run.Lifecycle == "running") &&
		run.SealedAt == "" && run.NetworkSessions[session.DeviceID] == session.SessionID, nil
}

func (s *Server) networkTestDeviceState(ctx context.Context, session netplane.Session) (networkTestSessionState, error) {
	var device contracts.Device
	if _, err := s.Net.DB.Get(ctx, "device", session.DeviceID, &device); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return networkTestSessionState{State: "not_ready", Code: "DEVICE_NOT_FOUND"}, nil
		}
		return networkTestSessionState{}, err
	}
	if device.DeviceID != session.DeviceID || device.Presence.Status != "present" {
		return networkTestSessionState{State: "not_ready", Code: "DEVICE_NOT_PRESENT"}, nil
	}
	if device.Control.Status != "connected" {
		return networkTestSessionState{State: "not_ready", Code: "DEVICE_CONTROL_NOT_CONNECTED"}, nil
	}
	if ready := device.Readiness["program"]; ready.Status != "ready" {
		return networkTestSessionState{State: "not_ready", Code: "DEVICE_PROGRAM_NOT_READY"}, nil
	}
	if device.PlatformIdentityRef == "" || device.BootIdentity == "" || device.ConnectionGeneration == "" {
		return networkTestSessionState{State: "not_ready", Code: "DEVICE_CAPTURE_IDENTITY_INCOMPLETE"}, nil
	}
	if !netplane.NetworkTestDeviceScopeMatches(session, device) {
		return networkTestSessionState{State: "not_ready", Code: "DEVICE_CAPTURE_IDENTITY_CHANGED"}, nil
	}
	return networkTestSessionState{State: "ready"}, nil
}

// Network readiness is the frozen-definition capture admission. Without an
// explicit definitionHash there is no definition context to validate, so the
// projection reports not_ready instead of inferring one from the Session.
func (s *Server) networkTestNetworkState(ctx context.Context, workspace string, session netplane.Session, definitionHash, appID string) (networkTestSessionState, error) {
	if session.Owner.Kind == "run" {
		effectiveDefinition := definitionHash
		if effectiveDefinition == "" {
			effectiveDefinition = session.Owner.DefinitionHash
		}
		c := session.Capture
		if effectiveDefinition != session.Owner.DefinitionHash ||
			c.Scope.Authority.Kind != "definition" ||
			c.Scope.Authority.DefinitionHash != session.Owner.DefinitionHash ||
			c.Scope.WorkspaceID != workspace ||
			c.Scope.SessionID != session.SessionID ||
			c.Scope.DeviceID != session.DeviceID ||
			appID != "" && c.Scope.Requested.Kind == "apps" && !slices.Contains(c.Scope.Requested.AppIDs, appID) {
			return networkTestSessionState{State: "not_ready", Code: "NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED"}, nil
		}
		if (c.State != "ready" && c.State != "active") || c.ScopeHash == "" ||
			c.Grant.ScopeHash == "" || c.ScopeHash != c.Grant.ScopeHash ||
			c.GrantedRunID != session.Owner.RunID {
			return networkTestSessionState{State: "not_ready", Code: "NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED"}, nil
		}
		return networkTestSessionState{State: "ready"}, nil
	}
	if definitionHash == "" {
		return networkTestSessionState{State: "not_ready", Code: "NETWORK_DEFINITION_CONTEXT_REQUIRED"}, nil
	}
	if _, err := s.Net.ValidateCaptureReadiness(ctx, workspace, session.SessionID, session.DeviceID, definitionHash, appID); err != nil {
		var preparation *netplane.CapturePreparationError
		if errors.As(err, &preparation) {
			return networkTestSessionState{State: "not_ready", Code: preparation.Code}, nil
		}
		return networkTestSessionState{}, err
	}
	return networkTestSessionState{State: "ready"}, nil
}

// Mock is ready only when the Session pins a saved rule revision that the
// stored Mock set still publishes under the same hash.
func (s *Server) networkTestMockState(ctx context.Context, workspace string, session netplane.Session) (networkTestSessionState, error) {
	if session.MockSetID == "" && session.MockRevision == "" {
		return networkTestSessionState{State: "not_required"}, nil
	}
	if session.MockSetID == "" || session.MockRevision == "" || session.RuleRevision == "" ||
		session.RulesHash == "" || session.BindingID == "" {
		return networkTestSessionState{State: "not_ready", Code: "NETWORK_MOCK_PIN_INCOMPLETE"}, nil
	}
	var published struct {
		Revision     string `json:"revision"`
		WorkspaceID  string `json:"workspaceId"`
		RuleRevision string `json:"ruleRevision"`
		RulesHash    string `json:"rulesHash"`
	}
	if _, err := s.Net.DB.GetInWorkspace(ctx, "mock_set", session.MockSetID, workspace, &published); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return networkTestSessionState{State: "not_ready", Code: "NETWORK_MOCK_SET_NOT_FOUND"}, nil
		}
		return networkTestSessionState{}, err
	}
	if published.WorkspaceID != workspace || published.Revision != session.RulesHash ||
		published.RuleRevision != session.RuleRevision || published.RulesHash != session.RulesHash ||
		session.MockRevision != session.RulesHash {
		return networkTestSessionState{State: "not_ready", Code: "NETWORK_MOCK_REVISION_MISMATCH"}, nil
	}
	var binding contracts.Binding
	if _, err := s.Net.DB.GetInWorkspace(ctx, "binding", session.BindingID, workspace, &binding); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return networkTestSessionState{State: "not_ready", Code: "NETWORK_MOCK_BINDING_NOT_FOUND"}, nil
		}
		return networkTestSessionState{}, err
	}
	ownerMatches := binding.OwnerScope == session.Owner.Kind && binding.OwnerID != ""
	if session.Owner.Kind == "run" {
		ownerMatches = binding.OwnerScope == "run" && binding.OwnerID == session.Owner.RunID
	} else {
		ownerMatches = ownerMatches && binding.OwnerID == session.SessionID
	}
	bindingMatches := ownerMatches &&
		binding.BindingID == session.BindingID && binding.SessionID == session.SessionID &&
		binding.DeviceID == session.DeviceID && binding.MockSetID == session.MockSetID &&
		binding.MockRevision == session.MockRevision && binding.RuleRevision == session.RuleRevision &&
		binding.ScopeHash == contracts.NetworkBindingScopeHash(session.RulesHash, binding.Environment)
	bindingUsable := binding.State == "active" && binding.Ready && binding.ClosedAt == ""
	if session.Owner.Kind == "run" && binding.AttemptID != "" {
		var attempt contracts.Attempt
		if _, err := s.Net.DB.GetInWorkspace(ctx, "attempt", binding.AttemptID, workspace, &attempt); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return networkTestSessionState{State: "not_ready", Code: "NETWORK_MOCK_BINDING_MISMATCH"}, nil
			}
			return networkTestSessionState{}, err
		}
		bindingMatches = bindingMatches &&
			attempt.AttemptID == binding.AttemptID &&
			attempt.RunID == session.Owner.RunID &&
			attempt.DeviceID == session.DeviceID &&
			attempt.BindingID == binding.BindingID
		if attempt.SealedAt == "" {
			bindingMatches = bindingMatches && attempt.Lifecycle == "running"
		} else {
			// A Run Session is paused between attempts. Its exact last binding
			// remains the committed Mock proof after the attempt is sealed.
			bindingMatches = bindingMatches && attempt.Lifecycle != "running"
			bindingUsable = binding.State == "sealed" && !binding.Ready && binding.ClosedAt != ""
		}
	} else if session.Owner.Kind == "run" {
		bindingMatches = false
	}
	if !bindingMatches || !bindingUsable {
		return networkTestSessionState{State: "not_ready", Code: "NETWORK_MOCK_BINDING_MISMATCH"}, nil
	}
	return networkTestSessionState{State: "ready"}, nil
}
