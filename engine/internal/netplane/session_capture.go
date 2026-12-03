package netplane

import (
	"context"
	"errors"
	"slices"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Session owns product approval. Platform journals below it retain exact native
// operation IDs and configuration CAS; a product grant cannot invent OS rights.
func (n *Netplane) captureSession(ctx context.Context, p authz.Principal, workspace, id string) (s Session, revision int64, err error) {
	if err = captureAuthorize(p, workspace, "network.manual"); err != nil {
		return
	}
	revision, err = n.DB.GetInWorkspace(ctx, "network_session", id, workspace, &s)
	if err == nil && (sessionPrincipal(s) != p.ID || s.Owner.Kind != "manual" || s.Owner.PrincipalID != p.ID) {
		err = errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	return
}

func (n *Netplane) saveSessionCapture(ctx context.Context, expected Session, capture contracts.NetworkSessionCapture, event string) (Session, error) {
	next := expected
	capture.UpdatedAt = store.Now()
	next.Capture = capture
	return n.saveCaptureTransition(ctx, expected, next, event)
}

func (n *Netplane) saveCaptureTransition(ctx context.Context, expected, next Session, event string, guards ...store.Doc) (Session, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var current Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &current)
	if err != nil {
		return current, err
	}
	if captureHash(current) != captureHash(expected) {
		return current, store.ErrConflict
	}
	current = next
	docs := append(guards, store.Doc{Kind: "network_session", ID: current.SessionID, Workspace: current.WorkspaceID, Value: current, Expected: &revision})
	if err = n.DB.Batch(ctx, docs, event, current.SessionID, nil); err == nil {
		if l := n.listeners[current.SessionID]; l != nil {
			l.session = current
		}
	}
	return current, err
}

func (n *Netplane) captureScope(ctx context.Context, s Session, params contracts.NetworkCapturePrepareParams) (scope contracts.NetworkCaptureAuthorityScope, device contracts.Device, err error) {
	if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return
	}
	if params.CaptureScope.Kind != "host-route" && params.CaptureScope.Kind != "explicit-proxy" {
		return scope, device, errors.New("NETWORK_CAPTURE_SCOPE_UNAVAILABLE")
	}
	// An independently owned host route does not require a Native execution session.
	nativeIdentityRequired := params.CaptureScope.Kind != "host-route"
	if device.DeviceID != s.DeviceID || device.PlatformIdentityRef == "" || device.Presence.Status != "present" || nativeIdentityRequired && (device.BootIdentity == "" || device.ConnectionGeneration == "") {
		err = errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_REQUIRED")
		return
	}
	if params.Authority.Kind == "definition" && s.Capture.ScopeHash != "" {
		old := s.Capture.Scope.Requested
		next := params.CaptureScope
		if (old.Kind == "host-route" || next.Kind == "host-route") && (old.Kind != next.Kind || old.HostRouteID != next.HostRouteID) {
			err = errors.New("HOST_ROUTE_CAPTURE_SOURCE_HANDOVER_UNSUPPORTED")
			return
		}
	}
	if params.CaptureScope.Kind == "host-route" {
		if len(params.ServiceIDs) != 0 {
			err = errors.New("HOST_ROUTE_CAPTURE_EXACT_ROUTE_REQUIRED")
			return
		}
		if n.HostRoutes == nil {
			err = errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
			return
		}
		if _, err = n.HostRoutes.SelectCapture(ctx, s.WorkspaceID, params.CaptureScope.HostRouteID, device); err != nil {
			return
		}
	}
	if params.Authority.Kind == "definition" {
		var definition map[string]any
		_, err = n.DB.GetInWorkspace(ctx, "definition", params.Authority.DefinitionHash, s.WorkspaceID, &definition)
		if errors.Is(err, store.ErrNotFound) {
			_, err = n.DB.GetInWorkspace(ctx, "exploration_definition", params.Authority.DefinitionHash, s.WorkspaceID, &definition)
			if err != nil {
				return
			}
			definitionHash, hashErr := contracts.ExplorationDefinitionHash(definition)
			if hashErr != nil {
				err = hashErr
				return
			}
			frozenWorkspace, ok := definition["workspaceSnapshot"].(map[string]any)
			devices, _ := definition["deviceIds"].([]any)
			selected := false
			for _, id := range devices {
				if id == s.DeviceID {
					selected = true
				}
			}
			if !ok || frozenWorkspace["workspaceId"] != s.WorkspaceID || definitionHash != params.Authority.DefinitionHash || !selected {
				err = errors.New("NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED")
				return
			}
		} else if err != nil {
			return
		} else if definition["definitionHash"] != params.Authority.DefinitionHash || definition["workspaceId"] != s.WorkspaceID {
			err = errors.New("NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED")
			return
		}
	} else if params.Authority.Kind != "manual" || params.Authority.PrincipalID != sessionPrincipal(s) {
		err = errors.New("NETWORK_SESSION_OWNER_CHANGED")
		return
	}
	resources := []string{"host-service-route:" + params.CaptureScope.HostRouteID}
	if params.CaptureScope.Kind == "explicit-proxy" {
		if len(params.ServiceIDs) != 0 {
			return scope, device, errors.New("EXPLICIT_PROXY_EXACT_ENDPOINT_REQUIRED")
		}
		resources = []string{"proxy-route:" + s.RouteID}
	}
	requested := params.CaptureScope
	requested.AppIDs = slices.Clone(requested.AppIDs)
	slices.Sort(requested.AppIDs)
	services := slices.Clone(params.ServiceIDs)
	slices.Sort(services)
	scope = contracts.NetworkCaptureAuthorityScope{Authority: params.Authority, WorkspaceID: s.WorkspaceID, SessionID: s.SessionID, DeviceID: s.DeviceID, DeviceIdentity: device.PlatformIdentityRef, BootIdentity: device.BootIdentity, ConnectionGeneration: device.ConnectionGeneration, Requested: requested, ResourceKeys: resources, Operations: []string{"attach", "switch", "detach", "restore"}, ServiceIDs: services}
	return
}

// PrepareCapture checks read-only prerequisites before freezing the proposed
// scope for effectful platform I/O. An uncertain plan is never replaced by a
// new prepare ID. Handover closes only this Session's previous capture, retaining
// its manual configuration for return.
func (n *Netplane) PrepareCapture(ctx context.Context, p authz.Principal, workspace string, params contracts.NetworkCapturePrepareParams) (Session, error) {
	ctx, release, lifecycleErr := n.beginSessionLifecycleOperation(ctx, params.SessionID)
	if lifecycleErr != nil {
		return Session{}, lifecycleErr
	}
	defer release()
	if err := contracts.Validate("NetworkCapturePrepareParams", params); err != nil {
		return Session{}, err
	}
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return s, err
	}
	if s.Generation != params.ExpectedGeneration || s.State != "active" {
		return s, store.ErrConflict
	}
	scope, device, err := n.captureScope(ctx, s, params)
	if err != nil {
		return s, err
	}
	if scope.Requested.Kind == "explicit-proxy" {
		return n.prepareExplicitProxyCapture(ctx, s, scope, device)
	}
	if isExplicitProxyCapture(s) {
		return s, errors.New("NETWORK_CAPTURE_SOURCE_HANDOVER_UNSUPPORTED")
	}
	if scope.Requested.Kind != "host-route" {
		return s, errors.New("NETWORK_CAPTURE_SCOPE_UNAVAILABLE")
	}
	if s.Capture.ScopeHash != "" {
		if s.Capture.ScopeHash == captureHash(scope) {
			// The unchanged scope still owns its material dispatch; prepare
			// resends this Session's own CA so a restarted Agent is repaired.
			if harmonyCaptureRequiresCA(s, device) {
				if err = n.prepareHarmonyCertificate(ctx, s); err != nil {
					return s, err
				}
			}
			return n.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: s.SessionID})
		}
		if s.Capture.State != "ready" && s.Capture.State != "active" && s.Capture.State != "authorization_required" {
			return s, errors.New("NETWORK_CAPTURE_RECONCILIATION_REQUIRED")
		}
	}
	if s.Capture.ScopeHash != "" {
		previous := s
		if s.Capture.Scope.Authority.Kind == "manual" && scope.Authority.Kind == "definition" {
			s.Handover.ManualOwner = s.Owner
			s.Handover.ManualCapture = s.Capture
		}
		// The scope switch is a live closer of the previous capture until this
		// call returns; afterwards a leftover closing state is interrupted.
		defer n.beginClosure(s.SessionID)()
		s.Capture.State = "closing"
		s, err = n.saveCaptureTransition(ctx, previous, s, "network.capture_scope_switch_intent")
		if err != nil {
			return s, err
		}
		if err = n.suspendSessionCapture(ctx, s); err != nil {
			return s, err
		}
	}
	s, err = n.prepareHostRouteCapture(ctx, s, scope, device)
	if err == nil && device.Platform == "harmony" && s.Capture.Facts.HostRouteTransport == "https" {
		err = n.prepareHarmonyCertificate(ctx, s)
	}
	return s, err
}

func (n *Netplane) AuthorizeCapture(ctx context.Context, p authz.Principal, workspace, requestID string, params contracts.NetworkCaptureAuthorizeParams) (Session, error) {
	ctx, release, lifecycleErr := n.beginSessionLifecycleOperation(ctx, params.SessionID)
	if lifecycleErr != nil {
		return Session{}, lifecycleErr
	}
	defer release()
	if err := p.Require("network.manual", workspace, true); err != nil {
		return Session{}, err
	}
	if err := contracts.Validate("NetworkCaptureAuthorizeParams", params); err != nil {
		return Session{}, err
	}
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return s, err
	}
	if s.Generation != params.ExpectedGeneration || s.Capture.ScopeHash != params.ScopeHash {
		return s, store.ErrConflict
	}
	if s.Capture.Grant.ScopeHash == s.Capture.ScopeHash && capturePermissionAdmissible(s.Capture) {
		return n.VerifyCapture(ctx, p, workspace, contracts.NetworkCaptureSessionParams{SessionID: s.SessionID})
	}
	if s.Capture.State != "authorization_required" && s.Capture.State != "ready" {
		return s, errors.New("NETWORK_CAPTURE_PREPARATION_REQUIRED")
	}
	c := s.Capture
	if c.Grant.ScopeHash != c.ScopeHash {
		c.Grant = contracts.NetworkCaptureGrant{Scope: c.Scope, ScopeHash: c.ScopeHash, ApprovedBy: p.ID, ApprovedAt: store.Now()}
	}
	s, err = n.saveSessionCapture(ctx, s, c, "network.capture_scope_approved")
	if err != nil {
		return s, err
	}
	if isExplicitProxyCapture(s) {
		return n.verifyExplicitProxyCapture(ctx, s)
	}
	if !isHostRouteCapture(s) {
		return s, errors.New("NETWORK_CAPTURE_SCOPE_UNAVAILABLE")
	}
	s, err = n.activateHostRouteCapture(ctx, s)
	if err != nil {
		return s, err
	}
	return n.verifyCaptureTrust(ctx, s)
}

func (n *Netplane) VerifyCapture(ctx context.Context, p authz.Principal, workspace string, params contracts.NetworkCaptureSessionParams) (result Session, resultErr error) {
	ctx, release, lifecycleErr := n.beginSessionLifecycleOperation(ctx, params.SessionID)
	if lifecycleErr != nil {
		return Session{}, lifecycleErr
	}
	defer release()
	defer func() {
		if resultErr == nil {
			result, resultErr = n.verifyCaptureTrust(ctx, result)
		}
	}()
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return s, err
	}
	if s.State != "active" || s.Capture.State == "closed" || s.Capture.State == "closing" {
		return s, errors.New("NETWORK_CAPTURE_SESSION_NOT_READY")
	}
	c := s.Capture
	if c.ScopeHash == "" {
		return s, errors.New("NETWORK_CAPTURE_PREPARATION_REQUIRED")
	}
	if isExplicitProxyCapture(s) {
		return n.verifyExplicitProxyCapture(ctx, s)
	}
	if !isHostRouteCapture(s) {
		return s, errors.New("NETWORK_CAPTURE_SCOPE_UNAVAILABLE")
	}
	return n.verifyHostRouteCapture(ctx, s)
}

func (n *Netplane) CaptureMaterials(ctx context.Context, p authz.Principal, workspace string, params contracts.NetworkCaptureSessionParams) (contracts.NetworkCaptureMaterials, error) {
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	material, err := n.captureMaterials(ctx, s)
	if err != nil {
		return material, err
	}
	return n.publishCaptureMaterials(ctx, s, material)
}

func (n *Netplane) captureMaterials(ctx context.Context, s Session) (contracts.NetworkCaptureMaterials, error) {
	if isExplicitProxyCapture(s) {
		return n.explicitProxyMaterials(ctx, s)
	}
	if isHostRouteCapture(s) {
		return n.hostRouteCaptureMaterials(ctx, s)
	}
	return contracts.NetworkCaptureMaterials{}, errors.New("NETWORK_CAPTURE_MATERIALS_UNAVAILABLE")
}

func (n *Netplane) CaptureEnvironment(ctx context.Context, p authz.Principal, workspace string, params contracts.NetworkCaptureSessionParams) (contracts.NetworkCaptureEnvironment, error) {
	s, _, err := n.captureSession(ctx, p, workspace, params.SessionID)
	if err != nil {
		return contracts.NetworkCaptureEnvironment{}, err
	}
	var device contracts.Device
	if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return contracts.NetworkCaptureEnvironment{}, err
	}
	out := contracts.NetworkCaptureEnvironment{ExplicitProxyAvailable: n.Routes != nil && s.RouteID != "", HostRouteAvailable: n.HostRoutes != nil && n.HostRoutes.SupportsCapture(device.Platform), Platform: device.Platform, RequestedScopes: []string{}, Limitations: []string{}}
	switch device.Platform {
	case "android", "ios", "harmony":
	default:
		return out, errors.New("NETWORK_CAPTURE_PLATFORM_UNAVAILABLE")
	}
	if out.HostRouteAvailable {
		out.RequestedScopes = append(out.RequestedScopes, "host-route")
	}
	if out.ExplicitProxyAvailable {
		out.RequestedScopes = append(out.RequestedScopes, "explicit-proxy")
	}
	out.CaptureAvailable = len(out.RequestedScopes) != 0
	return out, nil
}

// CapturePreparationError carries the current Session preparation facts before
// a Run or device input is dispatched. The caller can present its one owning
// Session, rather than manufacturing a failed case for missing system rights.
type CapturePreparationError struct {
	Session Session
	Code    string
}

func (e *CapturePreparationError) Error() string { return e.Code }

func (n *Netplane) ValidateCaptureSelection(ctx context.Context, workspace, sessionID, deviceID, definitionHash, appID string) (Session, error) {
	return n.validateCaptureSelection(ctx, workspace, sessionID, deviceID, definitionHash, appID, true)
}

func (n *Netplane) ValidateCaptureReadiness(ctx context.Context, workspace, sessionID, deviceID, definitionHash, appID string) (Session, error) {
	return n.validateCaptureSelection(ctx, workspace, sessionID, deviceID, definitionHash, appID, appID != "")
}

func (n *Netplane) validateCaptureSelection(ctx context.Context, workspace, sessionID, deviceID, definitionHash, appID string, checkApp bool) (Session, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		return s, err
	}
	reject := func(code string) (Session, error) { return s, &CapturePreparationError{Session: s, Code: code} }
	if s.Capture.State == "" {
		if s.SessionID != sessionID || s.DeviceID != deviceID || s.State != "active" || s.Owner.Kind != "manual" {
			return reject("NETWORK_CAPTURE_SESSION_NOT_READY")
		}
		return s, nil
	}
	if s.SessionID != sessionID || s.DeviceID != deviceID || s.State != "active" || s.Owner.Kind != "manual" || s.Capture.GrantedRunID != "" {
		return reject("NETWORK_CAPTURE_SESSION_NOT_READY")
	}
	c := s.Capture
	if c.State != "ready" || c.Grant.ScopeHash == "" || !capturePermissionAdmissible(c) {
		return reject("NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED")
	}
	if c.Scope.Authority.Kind != "definition" || c.Scope.Authority.DefinitionHash != definitionHash || c.Scope.WorkspaceID != workspace || c.Scope.SessionID != sessionID || c.Scope.DeviceID != deviceID || checkApp && c.Scope.Requested.Kind == "apps" && !slices.Contains(c.Scope.Requested.AppIDs, appID) {
		return reject("NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED")
	}
	if ca := NetworkTestCA(s); ca.State == "not_ready" {
		return reject(ca.Code)
	}
	var device contracts.Device
	if _, err := n.DB.Get(ctx, "device", deviceID, &device); err != nil {
		return s, err
	}
	if device.PlatformIdentityRef != c.Scope.DeviceIdentity || device.BootIdentity != c.Scope.BootIdentity || device.ConnectionGeneration != boundConnectionGeneration(s) {
		return reject("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	if isHostRouteCapture(s) {
		if err := n.hostRouteDefinitionAdmission(ctx, s); err != nil {
			return s, err
		}
	}
	if isExplicitProxyCapture(s) {
		if _, err := n.explicitProxyRoute(ctx, s, c.Scope); err != nil {
			return s, err
		}
	}
	return s, nil
}

// Global selection validation checks only the requested frozen scope. Current
// permission, connectivity and resource readiness belong to each device lane.
func (n *Netplane) ValidateCaptureScopeSelection(ctx context.Context, workspace, sessionID, deviceID, definitionHash, appID string) (Session, error) {
	var s Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &s); err != nil {
		return s, err
	}
	if s.SessionID != sessionID || s.WorkspaceID != workspace || s.DeviceID != deviceID || deviceID == "" {
		return s, errors.New("NETWORK_SESSION_SELECTION_INVALID")
	}
	c := s.Capture
	if c.ScopeHash == "" {
		return s, nil
	}
	if c.Scope.WorkspaceID != workspace || c.Scope.SessionID != sessionID || c.Scope.DeviceID != deviceID || c.Scope.Authority.Kind == "definition" && c.Scope.Authority.DefinitionHash != definitionHash || c.Scope.Requested.Kind == "apps" && !slices.Contains(c.Scope.Requested.AppIDs, appID) {
		return s, errors.New("NETWORK_CAPTURE_DEFINITION_SCOPE_CHANGED")
	}
	return s, nil
}

// Called under n.mu before a Run owns any binding. It consumes a grant for this
// frozen Run and approved source, never a nearby manual approval.
func (n *Netplane) captureRunAdmissionLocked(ctx context.Context, s Session, runID string) error {
	c := s.Capture
	if c.State != "ready" || c.Grant.ScopeHash == "" || c.Scope.Authority.Kind != "definition" || c.GrantedRunID != "" && c.GrantedRunID != runID || !capturePermissionAdmissible(c) {
		return errors.New("NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED")
	}
	if ca := NetworkTestCA(s); ca.State == "not_ready" {
		return errors.New(ca.Code)
	}
	var run contracts.Run
	if _, err := n.DB.GetInWorkspace(ctx, "run", runID, s.WorkspaceID, &run); err != nil {
		return err
	}
	var device contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
		return err
	}
	if run.DefinitionHash != c.Scope.Authority.DefinitionHash {
		return errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	if device.PlatformIdentityRef != c.Scope.DeviceIdentity || device.BootIdentity != c.Scope.BootIdentity || device.ConnectionGeneration != boundConnectionGeneration(s) {
		return errors.New("NETWORK_CAPTURE_RUN_SCOPE_CHANGED")
	}
	if isExplicitProxyCapture(s) {
		if !explicitProxyGranted(s) {
			return errors.New("NETWORK_CAPTURE_RUN_AUTHORIZATION_REQUIRED")
		}
		_, err := n.explicitProxyGuardsLocked(ctx, s)
		return err
	}
	if isHostRouteCapture(s) {
		return n.hostRouteDefinitionAdmission(ctx, s)
	}
	return nil
}

// The active owner is singular. Handover records the manual resource owner for
// return, rather than retaining a second mutable principalId on Session.
func sessionPrincipal(s Session) string {
	if s.Owner.Kind == "manual" {
		return s.Owner.PrincipalID
	}
	return s.Handover.ManualOwner.PrincipalID
}
