package proxyroute

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

// Return read guards for the actual control owner. A transport-only projection
// supplies routeAddress; it is never written back over the manual session.
func (m *Manager) ownerDocuments(ctx context.Context, route Route) ([]store.Doc, contracts.NetworkSession, error) {
	var session contracts.NetworkSession
	revision, err := m.db.GetInWorkspace(ctx, "network_session", route.SessionID, route.WorkspaceID, &session)
	if err != nil {
		return nil, session, err
	}
	docs := []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: route.WorkspaceID, Expected: &revision, ReadOnly: true}}
	if route.CarrierID != "" {
		var carrier contracts.NetworkCaptureCarrier
		cr, err := m.db.GetInWorkspace(ctx, "network_capture_carrier", route.CarrierID, route.WorkspaceID, &carrier)
		if err != nil {
			return nil, session, err
		}
		if carrier.State != "planned" && carrier.State != "ready" {
			return nil, session, errors.New("PROXY_CARRIER_OWNER_CHANGED")
		}
		if carrier.AttemptID != "" && session.Owner.Kind != "run" {
			return nil, session, errors.New("PROXY_CARRIER_OWNER_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "network_capture_carrier", ID: carrier.CarrierID, Workspace: route.WorkspaceID, Expected: &cr, ReadOnly: true})
		session.Address = carrier.HostAddress
		return docs, session, nil
	}
	if route.EndpointID == "" {
		if session.State != "active" && session.State != "paused" {
			return nil, session, errors.New("PROXY_ROUTE_SESSION_CHANGED")
		}
		return docs, session, nil
	}
	var endpoint contracts.NetworkAttemptEndpoint
	endpointRevision, err := m.db.GetInWorkspace(ctx, "network_endpoint", route.EndpointID, route.WorkspaceID, &endpoint)
	if err != nil {
		return nil, session, err
	}
	if endpoint.State != "planned" && endpoint.State != "active" || session.State != "paused" || session.Owner.Kind != "run" {
		return nil, session, errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: route.WorkspaceID, Expected: &endpointRevision, ReadOnly: true})
	session.Address = endpoint.HostAddress
	return docs, session, nil
}
