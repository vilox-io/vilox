package proxyroute

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

// OwnsResource checks the route's actual closure owner, including child
// attempt/carrier routes whose resource does not belong to the parent session.
func OwnsResource(route Route, resource contracts.ResourceClosure) bool {
	if resource.ResourceID != route.ResourceID || resource.Kind != "proxy_route" || resource.DeviceID != route.DeviceID {
		return false
	}
	if route.CarrierID != "" {
		if route.AttemptID != "" {
			return resource.OwnerScope == "attempt" && resource.OwnerID == route.AttemptID
		}
		return route.RunID == "" && resource.OwnerScope == "network_session" && resource.OwnerID == route.SessionID
	}
	if route.EndpointID != "" {
		return route.RunID != "" && route.AttemptID != "" && resource.OwnerScope == "attempt" && resource.OwnerID == route.AttemptID
	}
	return route.RunID == "" && route.AttemptID == "" && resource.OwnerScope == "manual" && resource.OwnerID == route.SessionID
}

// Closure retains the original resource association after the Run returns or
// the Engine restarts. Activation's current borrower/state guards do not grant
// or revoke ownership of an already admitted route.
func closeOwnerDocuments(route Route) []store.Doc {
	docs := []store.Doc{{Kind: "network_session", ID: route.SessionID, Workspace: route.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var s contracts.NetworkSession
		if contracts.DecodeJSON(raw, &s) != nil || s.SessionID != route.SessionID || s.WorkspaceID != route.WorkspaceID || s.DeviceID != route.DeviceID ||
			route.CarrierID == "" && route.EndpointID == "" && (s.RouteID != route.RouteID || s.Address != route.HostAddress) {
			return errors.New("PROXY_ROUTE_SESSION_CHANGED")
		}
		return nil
	}}}
	if route.CarrierID != "" {
		docs = append(docs, store.Doc{Kind: "network_capture_carrier", ID: route.CarrierID, Workspace: route.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var c contracts.NetworkCaptureCarrier
			if contracts.DecodeJSON(raw, &c) != nil || c.CarrierID != route.CarrierID || c.WorkspaceID != route.WorkspaceID || c.RouteID != route.RouteID ||
				c.Owner.NetworkSessionID != route.SessionID || c.Owner.DeviceID != route.DeviceID || c.HostAddress != route.HostAddress || c.DeviceAddress != route.ProxyAddress ||
				c.PlatformIdentityRef != route.PlatformIdentityRef || c.DebugTarget != route.DebugTarget || c.BootIdentity != route.BootIdentity || c.ConnectionGeneration != route.ConnectionGeneration ||
				c.Kind != route.Kind || c.RunID != route.RunID || c.AttemptID != route.AttemptID || route.EndpointID != "" {
				return errors.New("PROXY_CARRIER_OWNER_CHANGED")
			}
			return nil
		}})
	} else if route.EndpointID != "" {
		docs = append(docs, store.Doc{Kind: "network_endpoint", ID: route.EndpointID, Workspace: route.WorkspaceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
			var e contracts.NetworkAttemptEndpoint
			if contracts.DecodeJSON(raw, &e) != nil || e.EndpointID != route.EndpointID || e.WorkspaceID != route.WorkspaceID || e.RouteID != route.RouteID ||
				e.SessionID != route.SessionID || e.DeviceID != route.DeviceID || e.PlatformIdentityRef != route.PlatformIdentityRef || e.HostAddress != route.HostAddress ||
				e.ProxyAddress != route.ProxyAddress || e.Kind != route.Kind || e.RunID != route.RunID || e.AttemptID != route.AttemptID {
				return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
			}
			return nil
		}})
	}
	return docs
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
	if err != nil || session.DeviceID != route.DeviceID {
		return nil, session, errors.New("PROXY_ROUTE_SESSION_CHANGED")
	}
	docs := []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: route.WorkspaceID, Expected: &revision, ReadOnly: true}}
	if route.CarrierID != "" {
		var carrier contracts.NetworkCaptureCarrier
		cr, err := m.db.GetInWorkspace(ctx, "network_capture_carrier", route.CarrierID, route.WorkspaceID, &carrier)
		if err != nil || carrier.RouteID != route.RouteID || carrier.Owner.NetworkSessionID != route.SessionID || carrier.Owner.DeviceID != route.DeviceID || carrier.HostAddress != route.HostAddress || carrier.DeviceAddress != route.ProxyAddress || carrier.RunID != route.RunID || carrier.AttemptID != route.AttemptID || carrier.State != "planned" && carrier.State != "ready" {
			return nil, session, errors.New("PROXY_CARRIER_OWNER_CHANGED")
		}
		if carrier.AttemptID != "" && (session.Owner.Kind != "run" || session.Owner.RunID != carrier.RunID) {
			return nil, session, errors.New("PROXY_CARRIER_OWNER_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "network_capture_carrier", ID: carrier.CarrierID, Workspace: route.WorkspaceID, Expected: &cr, ReadOnly: true})
		session.Address = carrier.HostAddress
		return docs, session, nil
	}
	if route.EndpointID == "" {
		if route.RunID != "" || route.AttemptID != "" || session.RouteID != route.RouteID || session.Address != route.HostAddress || session.State != "active" && session.State != "paused" {
			return nil, session, errors.New("PROXY_ROUTE_SESSION_CHANGED")
		}
		return docs, session, nil
	}
	var endpoint contracts.NetworkAttemptEndpoint
	endpointRevision, err := m.db.GetInWorkspace(ctx, "network_endpoint", route.EndpointID, route.WorkspaceID, &endpoint)
	if err != nil || endpoint.RouteID != route.RouteID || endpoint.SessionID != session.SessionID || endpoint.RunID != route.RunID || endpoint.AttemptID != route.AttemptID || endpoint.DeviceID != route.DeviceID || endpoint.PlatformIdentityRef != route.PlatformIdentityRef || endpoint.HostAddress != route.HostAddress || endpoint.ProxyAddress != route.ProxyAddress || endpoint.Kind != route.Kind || endpoint.State != "planned" && endpoint.State != "active" || session.State != "paused" || session.Owner.Kind != "run" || session.Owner.RunID != route.RunID {
		return nil, session, errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: route.WorkspaceID, Expected: &endpointRevision, ReadOnly: true})
	session.Address = endpoint.HostAddress
	return docs, session, nil
}
