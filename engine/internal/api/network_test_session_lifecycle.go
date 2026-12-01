package api

import (
	"context"
	"errors"
	"slices"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

type networkTestSessionStartParams struct {
	DeviceID              string                            `json:"deviceId"`
	DefinitionHash        string                            `json:"definitionHash"`
	CaptureScope          contracts.NetworkCaptureScope     `json:"captureScope"`
	Authority             contracts.NetworkCaptureAuthority `json:"authority"`
	ServiceIDs            []string                          `json:"serviceIds"`
	ConfigurationPlanHash string                            `json:"configurationPlanHash"`
}

type networkTestSessionStopParams struct {
	SessionRef       string `json:"sessionRef"`
	ExpectedRevision string `json:"expectedRevision"`
}

// networkTestSessionClosure is the final fact of a stopped NetworkTestSession.
type networkTestSessionClosure struct {
	SessionRef   string `json:"sessionRef"`
	Revision     string `json:"revision"`
	DeviceID     string `json:"deviceId"`
	State        string `json:"state"`
	CaptureState string `json:"captureState,omitempty"`
	Closed       bool   `json:"closed"`
}

// startNetworkTestSession orchestrates the existing open, prepare, authorize
// and verify lifecycle for one frozen-definition scope. A failure
// before the Session is authorized closes the Session created by this call.
func (s *Server) startNetworkTestSession(ctx context.Context, p authz.Principal, workspace, requestID string, params networkTestSessionStartParams) (result networkTestSession, resultErr error) {
	if params.DeviceID == "" || params.DefinitionHash == "" ||
		params.Authority.Kind != "definition" || params.Authority.PrincipalID != "" ||
		params.Authority.DefinitionHash != params.DefinitionHash {
		return result, errors.New("NETWORK_TEST_SESSION_SCOPE_INVALID")
	}
	// The public contract lets callers omit serviceIds. Normalize the typed
	// zero value before delegating to the lower-level capture contract, which
	// distinguishes an absent array from an explicit empty array.
	if params.ServiceIDs == nil {
		params.ServiceIDs = []string{}
	}
	device, err := s.Authority.Device(ctx, params.DeviceID)
	if err != nil {
		return result, err
	}
	if params.CaptureScope.Kind == "" {
		if len(params.ServiceIDs) != 0 {
			return result, errors.New("NETWORK_TEST_SESSION_SCOPE_INVALID")
		}
		params.CaptureScope, err = s.defaultNetworkTestCaptureScope(ctx, workspace, params.DefinitionHash, device)
		if err != nil {
			return result, err
		}
	}
	opened, openErr := s.openAutomaticNetwork(ctx, p, workspace, device, nil)
	sessionID := ""
	var session netplane.Session
	if openErr != nil {
		var routeErr *routePreparationError
		if errors.As(openErr, &routeErr) {
			sessionID = routeErr.sessionID
		}
	} else {
		var ok bool
		if session, ok = opened.(netplane.Session); !ok {
			return result, errors.New("NETWORK_TEST_SESSION_OPEN_INVALID")
		}
		sessionID = session.SessionID
	}
	defer func() {
		if resultErr == nil || sessionID == "" {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if closeErr := s.Net.CloseSession(cleanup, workspace, sessionID); closeErr != nil && !errors.Is(closeErr, store.ErrNotFound) {
			resultErr = errors.Join(resultErr, closeErr)
		}
	}()
	if openErr != nil {
		return result, openErr
	}
	if err = s.requireIOSConfigurationControl(ctx, p, workspace, sessionID, params.CaptureScope.Kind); err != nil {
		return result, err
	}
	prepared, err := s.Net.PrepareCapture(ctx, p, workspace, contracts.NetworkCapturePrepareParams{
		SessionID: sessionID, ExpectedGeneration: session.Generation,
		CaptureScope: params.CaptureScope, ServiceIDs: params.ServiceIDs, Authority: params.Authority,
	})
	if err != nil {
		return result, err
	}
	if err = networkTestSessionScopeMatches(prepared, workspace, params); err != nil {
		return result, err
	}
	if err = s.requireIOSConfigurationControl(ctx, p, workspace, sessionID, ""); err != nil {
		return result, err
	}
	_, err = s.Net.AuthorizeCapture(ctx, p, workspace, requestID, contracts.NetworkCaptureAuthorizeParams{
		SessionID: sessionID, ExpectedGeneration: prepared.Generation,
		ScopeHash: prepared.Capture.ScopeHash, ConfigurationPlanHash: params.ConfigurationPlanHash,
	})
	// Only the typed "reviewed plan hash missing" failure leaves the prepared
	// Session open; the lifecycle then computes authorization_required with the
	// same exact code on every read. Every other authorize or verify failure
	// closes this Session (deferred cleanup) and is returned unchanged, so no
	// Run can start on it.
	var planReview *netplane.ConfigurationPlanReviewError
	if err != nil {
		if !errors.As(err, &planReview) {
			return result, err
		}
	} else if device.Platform != "android" || params.CaptureScope.Kind != "apps" {
		// Android app capture authorization already completes VerifyCapture,
		// including the active Android trust store check for this exact scope.
		if _, err = s.Net.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: sessionID}); err != nil {
			return result, err
		}
	}
	if _, err = s.Store.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return result, err
	}
	result, err = s.projectNetworkTestSession(ctx, workspace, session, params.DefinitionHash, "")
	if err != nil {
		return result, err
	}
	// The computed projection must agree with the typed failure; anything else
	// is a contradiction and must not leave an open Session behind.
	if planReview != nil && (result.State != "authorization_required" || result.Network.Code != planReview.Code) {
		return result, errors.New("NETWORK_TEST_SESSION_AUTHORIZATION_STATE_INCONSISTENT")
	}
	return result, nil
}

func (s *Server) defaultNetworkTestCaptureScope(ctx context.Context, workspace, definitionHash string, device contracts.Device) (contracts.NetworkCaptureScope, error) {
	var definition workersup.Definition
	if _, err := s.Store.GetInWorkspace(ctx, "definition", definitionHash, workspace, &definition); err != nil {
		return contracts.NetworkCaptureScope{}, err
	}
	if definition.DefinitionHash != definitionHash || definition.WorkspaceID != workspace {
		return contracts.NetworkCaptureScope{}, errors.New("NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED")
	}
	// A definition that prepares a Lab reverse route for this device keeps that
	// exact owned route as its capture source: the fixture is the only endpoint
	// the case may reach, and the route is already bound to this boot. Business
	// definitions have no such receipt; their traffic belongs to the platform's
	// app-scoped source below.
	fixtureScope := func() (contracts.NetworkCaptureScope, bool, error) {
		preparation, _ := definition.Config["labPreparation"].(map[string]any)
		devices, _ := preparation["devices"].(map[string]any)
		receipt, _ := devices[device.DeviceID].(map[string]any)
		routeID, _ := receipt["routeId"].(string)
		proofRef, _ := receipt["proofRef"].(string)
		origin, _ := receipt["deviceOrigin"].(string)
		if routeID == "" || proofRef == "" || origin == "" {
			return contracts.NetworkCaptureScope{}, false, nil
		}
		if s.Net.HostRoutes == nil {
			return contracts.NetworkCaptureScope{}, false, errors.New("NETWORK_FIXTURE_ROUTE_REQUIRED")
		}
		route, err := s.Net.HostRoutes.Get(ctx, workspace, routeID)
		if err != nil || route.Kind != "reverse" || route.RouteID != routeID || route.ProofRef != proofRef ||
			route.DeviceOrigin != origin || route.State != "ready" || route.DeviceID != device.DeviceID ||
			route.PlatformIdentityRef != device.PlatformIdentityRef || route.BootIdentity != device.BootIdentity ||
			route.ConnectionGeneration != device.ConnectionGeneration {
			return contracts.NetworkCaptureScope{}, false, errors.New("NETWORK_FIXTURE_ROUTE_NOT_READY")
		}
		return contracts.NetworkCaptureScope{Kind: "host-route", HostRouteID: routeID}, true, nil
	}
	switch {
	case device.Platform == "harmony" && device.Kind == "simulator":
		if scope, ok, err := fixtureScope(); err != nil {
			return contracts.NetworkCaptureScope{}, err
		} else if ok {
			return scope, nil
		}
	case device.Platform == "ios" && device.Kind == "physical":
		return contracts.NetworkCaptureScope{Kind: "connection"}, nil
	}
	var ws contracts.Workspace
	if _, err := s.Store.GetInWorkspace(ctx, "workspace", workspace, workspace, &ws); err != nil {
		return contracts.NetworkCaptureScope{}, err
	}
	appID := ws.Apps[device.Platform]
	if appID == "" {
		return contracts.NetworkCaptureScope{}, errors.New("NETWORK_CAPTURE_APP_SCOPE_REQUIRED")
	}
	return contracts.NetworkCaptureScope{Kind: "apps", AppIDs: []string{appID}}, nil
}

// networkTestSessionScopeMatches compares the persisted scope with the request
// before any approval is recorded. The scope hash itself stays owned by netplane.
func networkTestSessionScopeMatches(session netplane.Session, workspace string, params networkTestSessionStartParams) error {
	c := session.Capture
	scope := c.Scope
	requested := scope.Requested
	if c.ScopeHash == "" || session.WorkspaceID != workspace || session.DeviceID != params.DeviceID ||
		scope.WorkspaceID != workspace || scope.SessionID != session.SessionID || scope.DeviceID != params.DeviceID ||
		scope.Authority != params.Authority ||
		requested.Kind != params.CaptureScope.Kind || requested.HostRouteID != params.CaptureScope.HostRouteID ||
		!sameStringSet(requested.AppIDs, params.CaptureScope.AppIDs) ||
		!sameStringSet(scope.ServiceIDs, params.ServiceIDs) {
		return errors.New("NETWORK_TEST_SESSION_SCOPE_MISMATCH")
	}
	return nil
}

func sameStringSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// stopNetworkTestSession uses the existing formal close. An ended Session is
// returned unchanged, so a repeated stop reports the same final facts.
func (s *Server) stopNetworkTestSession(ctx context.Context, p authz.Principal, workspace string, params networkTestSessionStopParams) (networkTestSessionClosure, error) {
	var session netplane.Session
	if _, err := s.Store.GetInWorkspace(ctx, "network_session", params.SessionRef, workspace, &session); err != nil {
		return networkTestSessionClosure{}, err
	}
	if session.State != "ended" {
		if session.Generation != params.ExpectedRevision {
			return networkTestSessionClosure{}, store.ErrConflict
		}
		if session.Owner.Kind != "manual" || session.Owner.RunID != "" {
			return networkTestSessionClosure{}, errors.New("SESSION_BORROWED")
		}
		if err := s.requireIOSConfigurationControl(ctx, p, workspace, session.SessionID, ""); err != nil {
			return networkTestSessionClosure{}, err
		}
		if err := s.Net.CloseSession(ctx, workspace, session.SessionID); err != nil {
			return networkTestSessionClosure{}, err
		}
		if _, err := s.Store.GetInWorkspace(ctx, "network_session", session.SessionID, workspace, &session); err != nil {
			return networkTestSessionClosure{}, err
		}
		if session.State != "ended" {
			return networkTestSessionClosure{}, errors.New("NETWORK_TEST_SESSION_CLOSE_UNCONFIRMED")
		}
	}
	return networkTestSessionClosure{
		SessionRef: session.SessionID, Revision: session.Generation, DeviceID: session.DeviceID,
		State: session.State, CaptureState: session.Capture.State, Closed: true,
	}, nil
}
