package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func validCaptureOwnership(r androidCaptureRecord) bool {
	o, c := r.Ownership, r.Capture
	switch o.Kind {
	case "manual":
		return o.RunID == "" && o.AttemptID == "" && o.EndpointID == "" && o.Client == (contracts.NetworkEndpointClient{})
	case "attempt":
		return o.RunID != "" && o.AttemptID != "" && o.EndpointID != "" && o.Client.AppID != "" && o.Client.DefinitionHash != "" && o.Client.ClientGeneration != "" && len(c.AppIDs) == 1 && c.AppIDs[0] == o.Client.AppID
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
	if route.State != "ready" {
		return nil, errors.New("ANDROID_CAPTURE_ROUTE_CHANGED")
	}
	var closure contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, r.Capture.WorkspaceID, &closure)
	if err != nil {
		return nil, err
	}
	scope := "manual"
	if r.Ownership.Kind == "attempt" {
		scope = "attempt"
	}
	if closure.Kind != "proxy_route" || closure.OwnerScope != scope || closure.Status != "pending" {
		return nil, errors.New("ANDROID_CAPTURE_ROUTE_CLOSURE_CHANGED")
	}
	return []store.Doc{{Kind: "proxy_route", ID: route.RouteID, Workspace: route.WorkspaceID, Expected: &rr, ReadOnly: true}, {Kind: "closure", ID: route.ResourceID, Workspace: route.WorkspaceID, Expected: &cr, ReadOnly: true}}, nil
}
