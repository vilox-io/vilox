package proxyroute

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

func routeOwnsResource(route Route, resource contracts.ResourceClosure) bool {
	if route.EndpointID != "" {
		return route.RunID != "" && route.AttemptID != "" && resource.OwnerScope == "attempt" && resource.OwnerID == route.AttemptID
	}
	return route.RunID == "" && route.AttemptID == "" && resource.OwnerScope == "manual" && resource.OwnerID == route.SessionID
}

// Return read guards for the actual control owner. A transport-only projection
// supplies routeAddress; it is never written back over the manual session.
func (m *Manager) ownerDocuments(ctx context.Context, route Route) ([]store.Doc, contracts.NetworkSession, error) {
	var session contracts.NetworkSession
	revision, err := m.db.GetInWorkspace(ctx, "network_session", route.SessionID, route.WorkspaceID, &session)
	if err != nil || session.DeviceID != route.DeviceID {
		return nil, session, errors.New("PROXY_ROUTE_SESSION_CHANGED")
	}
	docs := []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: route.WorkspaceID, Expected: &revision, ReadOnly: true}}
	if route.EndpointID == "" {
		if route.RunID != "" || route.AttemptID != "" || session.RouteID != route.RouteID || session.Address != route.HostAddress || session.State != "active" && session.State != "paused" {
			return nil, session, errors.New("PROXY_ROUTE_SESSION_CHANGED")
		}
		return docs, session, nil
	}
	var endpoint contracts.NetworkAttemptEndpoint
	endpointRevision, err := m.db.GetInWorkspace(ctx, "network_endpoint", route.EndpointID, route.WorkspaceID, &endpoint)
	if err != nil || endpoint.RouteID != route.RouteID || endpoint.SessionID != session.SessionID || endpoint.RunID != route.RunID || endpoint.AttemptID != route.AttemptID || endpoint.DeviceID != route.DeviceID || endpoint.PlatformIdentityRef != route.PlatformIdentityRef || endpoint.HostAddress != route.HostAddress || endpoint.ProxyAddress != route.ProxyAddress || endpoint.Kind != route.Kind || endpoint.State != "planned" && endpoint.State != "active" || session.State != "paused" || session.BorrowedBy != route.RunID {
		return nil, session, errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: route.WorkspaceID, Expected: &endpointRevision, ReadOnly: true})
	session.Address = endpoint.HostAddress
	return docs, session, nil
}
