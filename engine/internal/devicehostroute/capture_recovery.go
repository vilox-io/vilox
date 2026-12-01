package devicehostroute

import (
	"context"

	"dev.vilox/engine/internal/store"
)

// ClosedCaptureLeaseGuards joins the consumer's environment-return transaction
// to the independently retired route and relay.
func (m *Manager) ClosedCaptureLeaseGuards(ctx context.Context, selected Selection, id string) ([]store.Doc, error) {
	unlock, err := m.lock(ctx, selected.Route.RouteID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	route, closure, rr, cr, err := m.load(ctx, selected.Route.WorkspaceID, selected.Route.RouteID)
	if err != nil {
		return nil, err
	}
	relay, relayRevision, err := m.relayReceipt(ctx, route)
	if err != nil {
		return nil, err
	}
	return []store.Doc{
		{Kind: "host_service_route", ID: route.RouteID, Workspace: route.WorkspaceID, Expected: &rr, ReadOnly: true},
		{Kind: "closure", ID: closure.ResourceID, Workspace: route.WorkspaceID, Expected: &cr, ReadOnly: true},
		{Kind: "host_route_relay", ID: relay.RelayID, Workspace: route.WorkspaceID, Expected: &relayRevision, ReadOnly: true},
	}, nil
}
