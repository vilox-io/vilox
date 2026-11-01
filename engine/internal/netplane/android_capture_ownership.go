package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func validCaptureOwnership(r androidCaptureRecord) bool {
	o, c, route := r.Ownership, r.Capture, r.Route
	if o.BindingID != c.BindingID || o.RouteID != c.Owner.RouteID || route.RouteID != o.RouteID || route.SessionID != c.SessionID || route.WorkspaceID != c.WorkspaceID || route.DeviceID != c.Owner.DeviceID || route.ProxyAddress != r.Plan.ProxyAddress {
		return false
	}
	switch o.Kind {
	case "manual":
		return o.RunID == "" && o.AttemptID == "" && o.EndpointID == "" && o.Client == (contracts.NetworkEndpointClient{}) && route.RunID == "" && route.AttemptID == "" && route.EndpointID == ""
	case "attempt":
		return o.RunID != "" && o.AttemptID != "" && o.EndpointID != "" && o.Client.AppID != "" && o.Client.DefinitionHash != "" && o.Client.ClientGeneration != "" && route.RunID == o.RunID && route.AttemptID == o.AttemptID && route.EndpointID == o.EndpointID && len(c.AppIDs) == 1 && c.AppIDs[0] == o.Client.AppID
	default:
		return false
	}
}

// A later route revision cannot authorize the original native capture. These
// read guards join Prepare/Start admission rather than trusting an old probe.
func (s *AndroidCaptureService) captureRouteGuards(ctx context.Context, r androidCaptureRecord) ([]store.Doc, error) {
	var route contracts.ProxyRoute
	rr, err := s.n.DB.GetInWorkspace(ctx, "proxy_route", r.Ownership.RouteID, r.Capture.WorkspaceID, &route)
	if err != nil {
		return nil, err
	}
	if route.State != "ready" || route.ProofRef == "" || captureHash(route) != captureHash(r.Route) {
		return nil, errors.New("ANDROID_CAPTURE_ROUTE_CHANGED")
	}
	var closure contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, r.Capture.WorkspaceID, &closure)
	if err != nil {
		return nil, err
	}
	ownerID, scope := r.Capture.SessionID, "manual"
	if r.Ownership.Kind == "attempt" {
		ownerID, scope = r.Ownership.AttemptID, "attempt"
	}
	if closure.Kind != "proxy_route" || closure.OwnerScope != scope || closure.OwnerID != ownerID || closure.DeviceID != r.Device.DeviceID || closure.Status != "pending" || closure.ProofRef != route.ProofRef {
		return nil, errors.New("ANDROID_CAPTURE_ROUTE_CLOSURE_CHANGED")
	}
	return []store.Doc{{Kind: "proxy_route", ID: route.RouteID, Workspace: route.WorkspaceID, Expected: &rr, ReadOnly: true}, {Kind: "closure", ID: route.ResourceID, Workspace: route.WorkspaceID, Expected: &cr, ReadOnly: true}}, nil
}
