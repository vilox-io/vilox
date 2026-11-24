package netplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"net"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

// Explicit proxy capture owns sockets at a prepared HTTP proxy endpoint. It
// owns no OS proxy/VPN configuration and makes no source-App identity claim.
func isExplicitProxyCapture(s Session) bool {
	return s.Capture.Scope.Requested.Kind == "explicit-proxy"
}

func explicitProxyGranted(s Session) bool {
	c := s.Capture
	return isExplicitProxyCapture(s) && c.ScopeHash != "" && c.ScopeHash == captureHash(c.Scope) &&
		c.Grant.ScopeHash == c.ScopeHash && captureHash(c.Grant.Scope) == c.ScopeHash &&
		c.Grant.ApprovedBy == sessionPrincipal(s) && c.Facts.Permission == "granted" &&
		c.Facts.SourceStrength == "route-only" && c.Scope.WorkspaceID == s.WorkspaceID &&
		c.Scope.SessionID == s.SessionID && c.Scope.DeviceID == s.DeviceID
}

func explicitProxyRouteMatches(s Session, scope contracts.NetworkCaptureAuthorityScope, route contracts.ProxyRoute) bool {
	return route.RouteID == s.RouteID && route.WorkspaceID == s.WorkspaceID && route.SessionID == s.SessionID &&
		route.DeviceID == s.DeviceID && route.PlatformIdentityRef == scope.DeviceIdentity &&
		route.BootIdentity == scope.BootIdentity && route.ConnectionGeneration == boundConnectionGeneration(s) &&
		route.HostAddress == s.Address && route.EndpointID == "" && route.CarrierID == "" && route.ProofRef != "" && route.State == "ready"
}

func (n *Netplane) explicitProxyRoute(ctx context.Context, s Session, scope contracts.NetworkCaptureAuthorityScope) (contracts.ProxyRoute, error) {
	if n.Routes == nil || s.RouteID == "" {
		return contracts.ProxyRoute{}, errors.New("EXPLICIT_PROXY_PREPARED_ROUTE_REQUIRED")
	}
	route, err := n.Routes.GetReady(ctx, s.WorkspaceID, s.RouteID, s.DeviceID)
	if err != nil {
		return route, err
	}
	if !explicitProxyRouteMatches(s, scope, route) {
		return route, errors.New("EXPLICIT_PROXY_ROUTE_CHANGED")
	}
	return route, nil
}

func (n *Netplane) prepareExplicitProxyCapture(ctx context.Context, s Session, scope contracts.NetworkCaptureAuthorityScope, d contracts.Device) (Session, error) {
	next := s
	// The first preparation verifies the route against the scope being
	// published. An open Session does not have a capture generation yet.
	next.Capture.Scope = scope
	route, err := n.explicitProxyRoute(ctx, next, scope)
	if err != nil {
		return s, err
	}
	if s.Capture.ScopeHash != "" {
		if !isExplicitProxyCapture(s) {
			return s, errors.New("NETWORK_CAPTURE_SOURCE_HANDOVER_UNSUPPORTED")
		}
		if s.Capture.State != "ready" && s.Capture.State != "active" && s.Capture.State != "authorization_required" {
			return s, errors.New("NETWORK_CAPTURE_RECONCILIATION_REQUIRED")
		}
		if s.Capture.ScopeHash == captureHash(scope) {
			return n.verifyExplicitProxyCapture(ctx, s)
		}
	}
	if s.Capture.Scope.Authority.Kind == "manual" && scope.Authority.Kind == "definition" {
		next.Handover.ManualOwner, next.Handover.ManualCapture = s.Owner, s.Capture
	}
	now := store.Now()
	next.Capture = contracts.NetworkSessionCapture{State: "authorization_required", Scope: scope, ScopeHash: captureHash(scope), CreatedAt: now, UpdatedAt: now,
		Facts: contracts.NetworkCaptureFacts{Platform: d.Platform, SourceStrength: "route-only", Permission: "required", ResourceIDs: []string{route.ResourceID}, EvidenceRefs: []string{"proxy-route:" + route.RouteID + ":" + route.ProofRef}}}
	// Reuse the ordinary binding transition to fence/drain old keepalive,
	// HTTP/2 and upgraded producers before publishing a new approval scope.
	_, err = n.activate(ctx, s.WorkspaceID, s.DeviceID, s.SessionID, "manual", s.SessionID, s.Generation, s.RuleRevision, s.Rules, &s, func(binding contracts.Binding) ([]store.Doc, error) {
		var current Session
		revision, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
		if err != nil {
			return nil, err
		}
		if !sameSessionControl(current, s) {
			return nil, store.ErrConflict
		}
		next.BindingID = binding.BindingID
		next.MockSetID, next.MockRevision = binding.MockSetID, binding.MockRevision
		next.RuleRevision, next.MockStates = binding.RuleRevision, binding.MockStates
		return []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Expected: &revision, Value: next}}, nil
	}, nil, &networkEnvironment{})
	if err == nil && d.Platform == "harmony" && d.Kind == "simulator" {
		err = n.prepareHarmonyCertificate(ctx, next)
	}
	return next, err
}

func (n *Netplane) verifyExplicitProxyCapture(ctx context.Context, s Session) (Session, error) {
	if _, err := n.explicitProxyRoute(ctx, s, s.Capture.Scope); err != nil {
		return s, err
	}
	var d contracts.Device
	if _, err := n.DB.Get(ctx, "device", s.DeviceID, &d); err != nil {
		return s, err
	}
	if d.PlatformIdentityRef != s.Capture.Scope.DeviceIdentity || d.BootIdentity != s.Capture.Scope.BootIdentity || d.ConnectionGeneration != boundConnectionGeneration(s) {
		return s, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	bindingReady := listenerLive(l) && sameSession(l.session, s) && l.current != nil && l.current.Info.BindingID == s.BindingID && l.current.Info.OwnerScope == "manual" && l.current.Info.OwnerID == s.SessionID && l.current.Info.State == "active" && l.current.Info.Ready
	n.mu.Unlock()
	if !bindingReady {
		return s, errors.New("EXPLICIT_PROXY_BINDING_CHANGED")
	}
	c := s.Capture
	c.State, c.Facts.Permission = "authorization_required", "required"
	if c.ScopeHash != "" && c.ScopeHash == captureHash(c.Scope) && c.Grant.ScopeHash == c.ScopeHash && captureHash(c.Grant.Scope) == c.ScopeHash && c.Grant.ApprovedBy == sessionPrincipal(s) {
		c.State, c.Facts.Permission = "ready", "granted"
		c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{Kind: "explicit-proxy"}
	}
	// A live route admits the first real request, but is not traffic evidence.
	return n.saveSessionCapture(ctx, s, c, "network.explicit_proxy_verified")
}

// Borrow and route publication retain these revisions in their own CAS. Native
// capture has no resource here; the existing route/binding/endpoint FSM owns
// every producer and its actual close receipt.
func (n *Netplane) explicitProxyGuardsLocked(ctx context.Context, s Session) ([]store.Doc, error) {
	var route contracts.ProxyRoute
	rr, err := n.DB.GetInWorkspace(ctx, "proxy_route", s.RouteID, s.WorkspaceID, &route)
	if err != nil {
		return nil, err
	}
	if !explicitProxyRouteMatches(s, s.Capture.Scope, route) {
		return nil, errors.New("EXPLICIT_PROXY_ROUTE_CHANGED")
	}
	var resource contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, s.WorkspaceID, &resource)
	if err != nil {
		return nil, err
	}
	if resource.Kind != "proxy_route" || resource.OwnerScope != "manual" || resource.OwnerID != s.SessionID || resource.DeviceID != s.DeviceID || resource.Status != "pending" || resource.ProofRef != route.ProofRef {
		return nil, errors.New("EXPLICIT_PROXY_ROUTE_CLOSURE_CHANGED")
	}
	var d contracts.Device
	dr, err := n.DB.Get(ctx, "device", s.DeviceID, &d)
	if err != nil {
		return nil, err
	}
	if d.Fenced || d.Presence.Status != "present" || d.PlatformIdentityRef != s.Capture.Scope.DeviceIdentity || d.BootIdentity != s.Capture.Scope.BootIdentity || d.ConnectionGeneration != boundConnectionGeneration(s) {
		return nil, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	return []store.Doc{{Kind: "proxy_route", ID: route.RouteID, Workspace: s.WorkspaceID, Expected: &rr, ReadOnly: true}, {Kind: "closure", ID: route.ResourceID, Workspace: s.WorkspaceID, Expected: &cr, ReadOnly: true}, {Kind: "device", ID: s.DeviceID, Expected: &dr, ReadOnly: true}}, nil
}

func (n *Netplane) explicitProxyBindingLocked(l *listener, b *runtimeBinding) bool {
	s := l.session
	if !explicitProxyGranted(s) || s.Capture.State != "ready" || !b.Info.Ready || b.Info.State != "active" || b.Info.SessionID != s.SessionID || b.Info.DeviceID != s.DeviceID {
		return false
	}
	if s.Owner.Kind == "manual" {
		return s.State == "active" && b == l.current && b.Info.OwnerScope == "manual" && b.Info.OwnerID == s.SessionID && b.Info.BindingID == s.BindingID
	}
	e := l.endpoints[b.Info.AttemptID]
	return s.State == "paused" && s.Capture.Scope.Authority.Kind == "definition" && s.Owner.DefinitionHash == s.Capture.Scope.Authority.DefinitionHash &&
		s.Capture.GrantedRunID == s.Owner.RunID && b.Info.OwnerScope == "run" && b.Info.OwnerID == s.Owner.RunID &&
		e != nil && !e.closing && e.current == b && e.info.EndpointID == b.Info.EndpointID && e.info.BindingID == b.Info.BindingID &&
		e.info.State == "active" && e.info.RunID == s.Owner.RunID && e.info.DefinitionHash == s.Owner.DefinitionHash
}

func (n *Netplane) explicitProxySocketLocked(l *listener, b *runtimeBinding, listenAddress net.Addr, c net.Conn) (*contracts.ExplicitProxyFlowSource, error) {
	if !n.explicitProxyBindingLocked(l, b) {
		return nil, errors.New("EXPLICIT_PROXY_SCOPE_APPROVAL_REQUIRED")
	}
	if _, err := n.explicitProxyGuardsLocked(context.Background(), l.session); err != nil {
		return nil, err
	}
	source := &contracts.ExplicitProxyFlowSource{ConnectionID: store.ID("proxy_connection"), ScopeHash: l.session.Capture.ScopeHash, RouteID: l.session.RouteID, LocalAddress: c.LocalAddr().String(), RemoteAddress: c.RemoteAddr().String(), SourceStrength: "route-only"}
	if b.Info.AttemptID != "" {
		e := l.endpoints[b.Info.AttemptID]
		var route contracts.ProxyRoute
		if _, err := n.DB.GetInWorkspace(context.Background(), "proxy_route", e.info.RouteID, l.workspaceID, &route); err != nil {
			return nil, err
		}
		// A wildcard listener accepts connections on concrete local addresses.
		// Prove the route's bind identity using the listener that accepted this
		// socket; retain the concrete addresses above as connection evidence.
		if route.State != "ready" || route.ProofRef == "" || route.EndpointID != e.info.EndpointID || route.AttemptID != e.info.AttemptID || route.RunID != e.info.RunID || route.HostAddress != listenAddress.String() || route.HostAddress != e.info.HostAddress || route.ProxyAddress != e.info.ProxyAddress {
			return nil, errors.New("EXPLICIT_PROXY_ATTEMPT_ROUTE_CHANGED")
		}
		source.RouteID, source.EndpointID, source.AttemptID = e.info.RouteID, e.info.EndpointID, e.info.AttemptID
	}
	return source, nil
}

func (n *Netplane) explicitProxyRequestAllowed(l *listener, c *boundConn) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !isExplicitProxyCapture(l.session) {
		return c.explicitProxy == nil
	}
	if c.explicitProxy == nil || c.explicitProxy.ScopeHash != l.session.Capture.ScopeHash || !n.explicitProxyBindingLocked(l, c.binding) {
		return false
	}
	_, err := n.explicitProxyGuardsLocked(context.Background(), l.session)
	return err == nil
}

func (n *Netplane) startExplicitProxyAttempt(ctx context.Context, s Session, b contracts.Binding) error {
	var e contracts.NetworkAttemptEndpoint
	if _, err := n.DB.GetInWorkspace(ctx, "network_endpoint", b.EndpointID, s.WorkspaceID, &e); err != nil {
		return err
	}
	if n.Routes == nil {
		return errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	route, err := n.Routes.GetReady(ctx, s.WorkspaceID, e.RouteID, s.DeviceID)
	if err != nil {
		return err
	}
	if e.SessionID != s.SessionID || e.DeviceID != s.DeviceID || e.RunID != b.OwnerID || e.AttemptID != b.AttemptID || e.BindingID != b.BindingID || e.EndpointID != b.EndpointID || e.DefinitionHash != s.Owner.DefinitionHash || route.EndpointID != e.EndpointID || route.HostAddress != e.HostAddress || route.ProxyAddress != e.ProxyAddress {
		return errors.New("EXPLICIT_PROXY_ATTEMPT_OWNER_CHANGED")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[s.SessionID]
	if !listenerLive(l) || !sameSession(l.session, s) || l.current == nil || l.current.Info.BindingID != b.BindingID || !n.explicitProxyBindingLocked(l, l.current) {
		return errors.New("EXPLICIT_PROXY_ATTEMPT_OWNER_CHANGED")
	}
	return nil
}

// HTTP producers persist directly into the binding journal. Synchronizing reads
// only actual socket-attributed flows; it never dispatches native operations.
func (n *Netplane) syncExplicitProxyCapture(ctx context.Context, workspace, bindingID string) (bool, error) {
	var b contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &b); err != nil {
		return false, err
	}
	s, err := captureCurrentSession(ctx, n, workspace, b.SessionID)
	if err != nil || !isExplicitProxyCapture(s) {
		return false, err
	}
	flows, err := n.storedFlows(ctx, workspace, bindingID)
	if err != nil {
		return true, err
	}
	for _, flow := range flows {
		source := flow.ExplicitProxySource
		if source == nil || source.ScopeHash != s.Capture.ScopeHash || source.EndpointID != b.EndpointID || source.AttemptID != b.AttemptID || flow.BindingID != b.BindingID {
			continue
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		var current Session
		revision, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, workspace, &current)
		if err != nil {
			return true, err
		}
		if !sameSessionControl(current, s) {
			return true, store.ErrConflict
		}
		ref := "explicit-proxy-flow:" + flow.FlowID
		if slices.Contains(current.Capture.Facts.EvidenceRefs, ref) {
			return true, nil
		}
		current.Capture.Facts.ProxyVerified, current.Capture.Facts.TrafficVerified = true, true
		current.Capture.Facts.EvidenceRefs = append(current.Capture.Facts.EvidenceRefs, ref)
		current.Capture.UpdatedAt = store.Now()
		err = n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: s.SessionID, Workspace: workspace, Expected: &revision, Value: current}}, "network.explicit_proxy_traffic_observed", s.SessionID, map[string]any{"flowId": flow.FlowID, "sourceStrength": "route-only"})
		if err == nil {
			if l := n.listeners[s.SessionID]; l != nil {
				l.session = current
			}
		}
		return true, err
	}
	return true, nil
}

func (n *Netplane) explicitProxyMaterials(ctx context.Context, s Session) (contracts.NetworkCaptureMaterials, error) {
	ca, err := ReadHostCA(n.DB)
	if err != nil {
		return contracts.NetworkCaptureMaterials{}, err
	}
	n.mu.Lock()
	l := n.listeners[s.SessionID]
	if !listenerLive(l) || !sameSession(l.session, s) || !bytes.Equal(ca.Cert.Raw, l.CA.Cert.Raw) {
		n.mu.Unlock()
		return contracts.NetworkCaptureMaterials{}, errors.New("EXPLICIT_PROXY_LISTENER_CHANGED")
	}
	der := slices.Clone(l.CA.Cert.Raw)
	n.mu.Unlock()
	hash := digest.Hash(der)
	guide := fmt.Sprintf("<!doctype html><meta charset=utf-8><title>Explicit HTTP proxy CA</title><p>Session %s · CA SHA-256 %s</p><p>Configure only the owned client's explicit HTTP proxy. Capture covers the approved endpoint sockets, never App process identity. No system proxy, VPN, certificate installation or trust change is performed. HTTPS trust and actual App TLS acceptance require independent evidence.</p>", html.EscapeString(s.SessionID), hash)
	return contracts.NetworkCaptureMaterials{Platform: s.Capture.Facts.Platform, CaDer: base64.StdEncoding.EncodeToString(der), GuideHtml: guide, Sha256: map[string]string{"ca.cer": hash, "guide.html": digest.Hash([]byte(guide))}}, nil
}

func (n *Netplane) explicitProxyClosureFacts(ctx context.Context, s Session) (contracts.NetworkSessionCapture, error) {
	c := s.Capture
	var route contracts.ProxyRoute
	if _, err := n.DB.GetInWorkspace(ctx, "proxy_route", s.RouteID, s.WorkspaceID, &route); err != nil {
		return c, err
	}
	var resource contracts.ResourceClosure
	if _, err := n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, s.WorkspaceID, &resource); err != nil {
		return c, err
	}
	if route.SessionID != s.SessionID || route.DeviceID != s.DeviceID || route.State != "closed" || route.ProofRef == "" || resource.Kind != "proxy_route" || resource.OwnerID != s.SessionID || resource.Status != "closed" || resource.ProofRef != route.ProofRef {
		return c, errors.New("EXPLICIT_PROXY_ROUTE_CLOSE_UNCONFIRMED")
	}
	c.State = "closed"
	c.UpdatedAt = store.Now()
	c.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
	c.Facts.ProxyVerified = false
	c.Facts.EvidenceRefs = append(c.Facts.EvidenceRefs, "explicit-proxy-route-retired:"+route.RouteID+":"+route.ProofRef)
	return c, nil
}
