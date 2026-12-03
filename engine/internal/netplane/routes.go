package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

// The Serve completion signal is a local listener fact. Database state alone
// cannot prove that a phone still has a proxy to connect to.
func listenerLive(l *listener) bool {
	if l == nil || l.closing {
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

// ClaimProxyRoute runs before a platform mutation. The exact session snapshot
// and route plan are published as one transaction.
func (n *Netplane) ClaimProxyRoute(ctx context.Context, expected Session, route contracts.ProxyRoute) error {
	if route.EndpointID != "" {
		return n.claimEndpointRoute(ctx, expected, route)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[expected.SessionID]
	if n.shuttingDown || !listenerLive(l) || l.session.WorkspaceID != expected.WorkspaceID ||
		route.WorkspaceID != l.session.WorkspaceID ||
		route.State != "planned" || route.RouteID == "" || route.ResourceID == "" {
		return errors.New("PROXY_ROUTE_SESSION_CHANGED")
	}
	revision, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &Session{})
	if err != nil {
		return err
	}
	current := l.session
	current.RouteID = route.RouteID
	docs := []store.Doc{{Kind: "network_session", ID: current.SessionID, Workspace: current.WorkspaceID, Value: current, Expected: &revision},
		{Kind: "proxy_route", ID: route.RouteID, Workspace: current.WorkspaceID, Value: route, CreateOnly: true}}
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
	n.mu.Lock()
	l := n.listeners[sessionID]
	if !listenerLive(l) || l.session.WorkspaceID != workspace {
		n.mu.Unlock()
		return contracts.ProxyRoute{}, errors.New("PROXY_ROUTE_LISTENER_UNAVAILABLE")
	}
	session := l.session
	n.mu.Unlock()
	if session.DeviceID == "" {
		return contracts.ProxyRoute{}, errors.New("NETWORK_DEVICE_ASSOCIATION_REQUIRED")
	}
	if session.DeviceID != device.DeviceID {
		return contracts.ProxyRoute{}, errors.New("PROXY_ROUTE_DEVICE_MISMATCH")
	}
	return n.Routes.Prepare(ctx, session, device, request)
}

// ProxyEndpoint delivers an already prepared endpoint to a managed attempt client.
func (n *Netplane) ProxyEndpoint(ctx context.Context, workspace, sessionID, deviceID, runID, attemptID, bindingID string) (contracts.NetworkProxyEndpoint, error) {
	if n.Routes == nil {
		return contracts.NetworkProxyEndpoint{}, errors.New("NETWORK_RUN_ENDPOINT_NOT_ADMITTED")
	}
	n.mu.Lock()
	l := n.listeners[sessionID]
	if n.shuttingDown || !runEndpointMatches(l, workspace, runID, bindingID) || l.session.DeviceID != "" && l.session.DeviceID != deviceID {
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
	revision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", expected.EndpointID, workspace, &contracts.NetworkAttemptEndpoint{})
	if err != nil {
		return contracts.NetworkProxyEndpoint{}, err
	}
	stored := expected
	stored.Delivered = true
	docs := []store.Doc{{Kind: "network_endpoint", ID: stored.EndpointID, Workspace: workspace, Value: stored, Expected: &revision}}
	if err := n.DB.Batch(ctx, docs, "network.endpoint_delivered", stored.EndpointID, nil); err != nil {
		return contracts.NetworkProxyEndpoint{}, err
	}
	e.info = stored
	return contracts.NetworkProxyEndpoint{EndpointID: stored.EndpointID, AttemptID: stored.AttemptID, RouteID: route.RouteID, SessionID: stored.SessionID, BindingID: bindingID, ProxyAddress: stored.ProxyAddress, SourceStrength: "route-only"}, nil
}

func runEndpointMatches(l *listener, workspace, runID, bindingID string) bool {
	return listenerLive(l) && l.session.WorkspaceID == workspace && l.session.State == "paused" && l.session.Owner.RunID == runID && l.current != nil && l.current.Info.OwnerScope == "run" && l.current.Info.AttemptID != "" && l.current.Info.EndpointID != "" && l.current.Info.Ready && l.current.Info.State == "active"
}
