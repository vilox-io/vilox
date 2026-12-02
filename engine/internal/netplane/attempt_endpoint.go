package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
	"errors"
	"net"
	"net/http"
)

type attemptEndpoint struct {
	info    contracts.NetworkAttemptEndpoint
	net     net.Listener
	server  *http.Server
	done    chan struct{}
	current *runtimeBinding
	closing bool
}

func bindingResource(b contracts.Binding) contracts.ResourceClosure {
	r := lifecycle.BindingResource(b)
	if b.AttemptID != "" {
		r.OwnerScope, r.OwnerID = "attempt", b.AttemptID
	}
	return r
}

func (n *Netplane) claimEndpointRoute(ctx context.Context, expected Session, route contracts.ProxyRoute, closure contracts.ResourceClosure) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listeners[expected.SessionID]
	if n.shuttingDown || !listenerLive(l) || !sameSession(l.session, expected) || expected.State != "paused" {
		return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	e := l.endpoints[route.AttemptID]
	if e == nil || e.closing || e.info.State != "planned" || e.info.RouteID != "" || e.info.PlatformIdentityRef != route.PlatformIdentityRef || route.WorkspaceID != expected.WorkspaceID || route.State != "planned" || route.RouteID == "" || closure.ResourceID != route.ResourceID || closure.OwnerScope != "attempt" || closure.Status != "pending" {
		return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	var stored contracts.NetworkAttemptEndpoint
	revision, err := n.DB.GetInWorkspace(ctx, "network_endpoint", e.info.EndpointID, expected.WorkspaceID, &stored)
	if err != nil || stored.RouteID != "" || stored.State != "planned" {
		return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	var session Session
	sessionRevision, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, expected.WorkspaceID, &session)
	if err != nil {
		return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	stored.RouteID = route.RouteID
	docs := []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: session.WorkspaceID, Expected: &sessionRevision, ReadOnly: true}, {Kind: "network_endpoint", ID: stored.EndpointID, Workspace: session.WorkspaceID, Value: stored, Expected: &revision}, {Kind: "proxy_route", ID: route.RouteID, Workspace: session.WorkspaceID, Value: route, CreateOnly: true}, {Kind: "closure", ID: closure.ResourceID, Workspace: session.WorkspaceID, Value: closure, CreateOnly: true}}
	if err := n.DB.Batch(ctx, docs, "network.endpoint_route_planned", stored.EndpointID, nil); err != nil {
		return err
	}
	e.info = stored
	return nil
}

func (n *Netplane) RunEndpoints(ctx context.Context, workspace, run, device string) ([]contracts.NetworkAttemptEndpoint, error) {
	rows, err := n.DB.RunNetworkEndpoints(ctx, workspace, run, device)
	if err != nil {
		return nil, err
	}
	out := []contracts.NetworkAttemptEndpoint{}
	for _, raw := range rows {
		var e contracts.NetworkAttemptEndpoint
		if err := contracts.DecodeJSON(raw, &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}
