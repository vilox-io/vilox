package proxyroute

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
)

// OwnsResource checks the route's actual closure owner, including child
// attempt/carrier routes whose resource does not belong to the parent session.
func OwnsResource(route Route, resource contracts.ResourceClosure) bool {
	if route.CarrierID != "" {
		if route.AttemptID != "" {
			return resource.OwnerScope == "attempt"
		}
		return route.RunID == "" && resource.OwnerScope == "network_session"
	}
	if route.EndpointID != "" {
		return route.RunID != "" && route.AttemptID != "" && resource.OwnerScope == "attempt"
	}
	return route.RunID == "" && route.AttemptID == "" && resource.OwnerScope == "manual"
}

func closeDeviceMatches(route Route, d contracts.Device) bool {
	return d.DeviceID == route.DeviceID && d.Platform == route.Platform && d.Kind == route.RuntimeKind && d.PlatformIdentityRef == route.PlatformIdentityRef &&
		d.DebugTarget == route.DebugTarget && (route.BootIdentity == "" || d.BootIdentity == route.BootIdentity)
}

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
