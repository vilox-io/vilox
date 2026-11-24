package netplane

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

// Compare wire values, not Go's incidental numeric containers: stored dynamic
// rule bodies use json.Number while callers may hold exact integer Go values.
func sameSession(a, b Session) bool {
	left, leftErr := json.Marshal(a)
	right, rightErr := json.Marshal(b)
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}

// The Serve completion signal is a local listener fact. Database state alone
// cannot prove that a phone still has a proxy to connect to.
func listenerLive(l *listener) bool {
	if l == nil || l.closing || l.retiring {
		return false
	}
	select {
	case <-l.serveDone:
		return false
	default:
		return true
	}
}

func (n *Netplane) VerifyProxyListener(ctx context.Context, workspace, sessionID, deviceID, address string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[sessionID]
	if n.shuttingDown || !listenerLive(l) || l.session.WorkspaceID != workspace || l.session.SessionID != sessionID || l.session.DeviceID != deviceID {
		return errors.New("PROXY_ROUTE_LISTENER_UNAVAILABLE")
	}
	if l.session.Address == address {
		return nil
	}
	for _, carrier := range n.carriers {
		c := carrier.info
		if c.Owner.NetworkSessionID == sessionID && c.WorkspaceID == workspace && c.Owner.DeviceID == deviceID && c.HostAddress == address && !carrier.closing && carrier.net != nil {
			return nil
		}
	}
	for _, e := range l.endpoints {
		if !e.closing && e.info.HostAddress == address && (e.info.State == "planned" || e.info.State == "active") {
			select {
			case <-e.done:
				return errors.New("PROXY_ROUTE_LISTENER_UNAVAILABLE")
			default:
				return nil
			}
		}
	}
	return errors.New("PROXY_ROUTE_LISTENER_UNAVAILABLE")
}

// ClaimProxyRoute runs before a platform mutation. The exact session snapshot,
// route plan and cleanup obligation are published as one transaction.
func (n *Netplane) ClaimProxyRoute(ctx context.Context, expected Session, route contracts.ProxyRoute, closure contracts.ResourceClosure) error {
	if route.CarrierID != "" {
		return n.claimCarrierRoute(ctx, expected, route, closure)
	}
	if route.EndpointID != "" {
		return n.claimEndpointRoute(ctx, expected, route, closure)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	var current Session
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &current)
	if err != nil {
		return err
	}
	l := n.listeners[current.SessionID]
	if n.shuttingDown || !sameSession(current, expected) || !sessionRouteOwner(current, l) || !listenerLive(l) ||
		l.session.SessionID != current.SessionID || !sameSession(l.session, current) ||
		route.WorkspaceID != current.WorkspaceID || route.SessionID != current.SessionID || route.DeviceID != current.DeviceID || route.HostAddress != current.Address ||
		route.State != "planned" || route.RouteID == "" || route.ResourceID == "" || closure.ResourceID != route.ResourceID || closure.OwnerID != current.SessionID ||
		closure.OwnerScope != "manual" || closure.DeviceID != current.DeviceID || closure.Kind != "proxy_route" || closure.Status != "pending" {
		return errors.New("PROXY_ROUTE_SESSION_CHANGED")
	}
	docs, err := n.captureAdmissionLocked(ctx, current)
	if err != nil {
		return err
	}
	if route.Kind == "reverse" {
		// A missing transport mapping is not permission to inherit an old
		// unresolved owner's port. Keep its historical closing obligation.
		rows, err := n.DB.List(ctx, "proxy_route", "")
		if err != nil {
			return err
		}
		for _, raw := range rows {
			var previous contracts.ProxyRoute
			if err := contracts.DecodeJSON(raw, &previous); err != nil {
				return err
			}
			if previous.RouteID == current.RouteID || previous.Kind != "reverse" || previous.PlatformIdentityRef != route.PlatformIdentityRef || previous.ProxyAddress != route.ProxyAddress {
				continue
			}
			oldRevision, err := n.DB.GetInWorkspace(ctx, "proxy_route", previous.RouteID, previous.WorkspaceID, &previous)
			if err != nil || previous.State != "closed" || previous.ProofRef == "" {
				return errors.New("PROXY_ROUTE_PORT_OWNER_UNRESOLVED")
			}
			var priorClosure contracts.ResourceClosure
			closureRevision, err := n.DB.GetInWorkspace(ctx, "closure", previous.ResourceID, previous.WorkspaceID, &priorClosure)
			if err != nil || !proxyroute.OwnsResource(previous, priorClosure) || priorClosure.Status != "closed" || priorClosure.ProofRef != previous.ProofRef {
				return errors.New("PROXY_ROUTE_PORT_CLOSURE_UNCONFIRMED")
			}
			docs = append(docs, store.Doc{Kind: "proxy_route", ID: previous.RouteID, Workspace: previous.WorkspaceID, Expected: &oldRevision, ReadOnly: true},
				store.Doc{Kind: "closure", ID: previous.ResourceID, Workspace: previous.WorkspaceID, Expected: &closureRevision, ReadOnly: true})
		}
	}
	if current.RouteID != "" {
		var previous contracts.ProxyRoute
		oldRevision, err := n.DB.GetInWorkspace(ctx, "proxy_route", current.RouteID, current.WorkspaceID, &previous)
		if err != nil || previous.SessionID != current.SessionID || previous.DeviceID != current.DeviceID || previous.State != "closed" || previous.ProofRef == "" {
			return errors.New("PROXY_ROUTE_PREVIOUS_NOT_CLOSED")
		}
		var oldClosure contracts.ResourceClosure
		closureRevision, err := n.DB.GetInWorkspace(ctx, "closure", previous.ResourceID, current.WorkspaceID, &oldClosure)
		if err != nil || !proxyroute.OwnsResource(previous, oldClosure) || oldClosure.OwnerScope != "manual" || oldClosure.OwnerID != current.SessionID || oldClosure.Status != "closed" || oldClosure.ProofRef == "" || oldClosure.ProofRef != previous.ProofRef {
			return errors.New("PROXY_ROUTE_PREVIOUS_CLOSURE_UNCONFIRMED")
		}
		docs = append(docs, store.Doc{Kind: "proxy_route", ID: previous.RouteID, Workspace: current.WorkspaceID, Expected: &oldRevision, ReadOnly: true},
			store.Doc{Kind: "closure", ID: oldClosure.ResourceID, Workspace: current.WorkspaceID, Expected: &closureRevision, ReadOnly: true})
	}
	current.RouteID = route.RouteID
	docs = append(docs, store.Doc{Kind: "network_session", ID: current.SessionID, Workspace: current.WorkspaceID, Value: current, Expected: &revision},
		store.Doc{Kind: "proxy_route", ID: route.RouteID, Workspace: current.WorkspaceID, Value: route, CreateOnly: true},
		store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: current.WorkspaceID, Value: closure, CreateOnly: true})
	if err := n.DB.Batch(ctx, docs, "network.route_planned", route.RouteID, nil); err != nil {
		return err
	}
	l.session = current
	return nil
}

func (n *Netplane) PrepareProxyRoute(ctx context.Context, workspace, sessionID string, device contracts.Device, request contracts.ProxyRouteRequest) (contracts.ProxyRoute, error) {
	if n.Routes == nil {
		return contracts.ProxyRoute{}, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return contracts.ProxyRoute{}, err
	}
	if session.DeviceID == "" {
		return contracts.ProxyRoute{}, errors.New("NETWORK_DEVICE_ASSOCIATION_REQUIRED")
	}
	if session.DeviceID != device.DeviceID {
		return contracts.ProxyRoute{}, errors.New("PROXY_ROUTE_DEVICE_MISMATCH")
	}
	return n.Routes.Prepare(ctx, session, device, request)
}

// ProxyEndpoint delivers an already prepared endpoint to a managed attempt
// client. Explicit proxy clients use their session route before the Run starts.
func (n *Netplane) ProxyEndpoint(ctx context.Context, workspace, sessionID, deviceID, runID, bindingID string) (contracts.NetworkProxyEndpoint, error) {
	var sourceSession Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &sourceSession); err != nil {
		return contracts.NetworkProxyEndpoint{}, err
	}
	if isHostRouteCapture(sourceSession) || isExplicitProxyCapture(sourceSession) {
		return contracts.NetworkProxyEndpoint{}, errors.New("SOURCE_HAS_NO_PROXY_ENDPOINT")
	}

	if n.Routes == nil {
		return contracts.NetworkProxyEndpoint{}, errors.New("NETWORK_RUN_ENDPOINT_NOT_ADMITTED")
	}
	n.mu.Lock()
	l := n.listeners[sessionID]
	if n.shuttingDown || !runEndpointMatches(l, workspace, runID, bindingID) || l.session.DeviceID != deviceID {
		n.mu.Unlock()
		return contracts.NetworkProxyEndpoint{}, errors.New("NETWORK_RUN_ENDPOINT_NOT_ADMITTED")
	}
	e := l.endpoints[l.current.Info.AttemptID]
	if e == nil || e.closing || e.info.EndpointID != l.current.Info.EndpointID || e.info.AppID == "" {
		n.mu.Unlock()
		return contracts.NetworkProxyEndpoint{}, errors.New("NETWORK_MANAGED_APP_DECLARATION_REQUIRED")
	}
	expected := e.info
	n.mu.Unlock()
	route, err := n.Routes.GetReady(ctx, workspace, expected.RouteID, deviceID)
	if err != nil {
		return contracts.NetworkProxyEndpoint{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.shuttingDown || !runEndpointMatches(l, workspace, runID, bindingID) || e.closing || l.endpoints[expected.AttemptID] != e || route.EndpointID != expected.EndpointID || route.AttemptID != expected.AttemptID {
		return contracts.NetworkProxyEndpoint{}, errors.New("NETWORK_RUN_ENDPOINT_CHANGED")
	}
	var stored contracts.NetworkAttemptEndpoint
	revision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", expected.EndpointID, workspace, &stored)
	if err != nil || stored.State != "active" || stored.BindingID != bindingID || stored.RouteID != route.RouteID || stored.AppID != expected.AppID || stored.ClientGeneration != expected.ClientGeneration {
		return contracts.NetworkProxyEndpoint{}, errors.New("NETWORK_RUN_ENDPOINT_CHANGED")
	}
	stored.Delivered = true
	resource := contracts.ResourceClosure{ResourceID: runID + ":" + deviceID + ":network_clients", Kind: "managed_network_client", OwnerScope: "run", OwnerID: runID, DeviceID: deviceID, Critical: true, RequiredForVerdict: true, Status: "pending"}
	docs := []store.Doc{{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &revision}}
	var existing contracts.ResourceClosure
	if _, err := n.DB.GetInWorkspace(ctx, "closure", resource.ResourceID, workspace, &existing); errors.Is(err, store.ErrNotFound) {
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource, CreateOnly: true})
	} else if err != nil {
		return contracts.NetworkProxyEndpoint{}, err
	} else if existing.Status != "pending" || existing.Kind != "managed_network_client" || existing.OwnerScope != "run" || !existing.Critical || existing.OwnerID != runID || existing.DeviceID != deviceID {
		return contracts.NetworkProxyEndpoint{}, errors.New("NETWORK_CLIENT_ALREADY_RETIRED")
	}
	if err := n.DB.Batch(ctx, docs, "network.endpoint_delivered", stored.EndpointID, nil); err != nil {
		return contracts.NetworkProxyEndpoint{}, err
	}
	e.info = stored
	return contracts.NetworkProxyEndpoint{EndpointID: stored.EndpointID, AttemptID: stored.AttemptID, RouteID: route.RouteID, SessionID: stored.SessionID, BindingID: bindingID, ProxyAddress: stored.ProxyAddress, SourceStrength: "route-only"}, nil
}

func runEndpointMatches(l *listener, workspace, runID, bindingID string) bool {
	return listenerLive(l) && l.session.WorkspaceID == workspace && l.session.State == "paused" && l.session.Owner.RunID == runID && l.current != nil && l.current.Info.BindingID == bindingID && l.current.Info.OwnerScope == "run" && l.current.Info.OwnerID == runID && l.current.Info.AttemptID != "" && l.current.Info.EndpointID != "" && l.current.Info.Ready && l.current.Info.State == "active"
}
