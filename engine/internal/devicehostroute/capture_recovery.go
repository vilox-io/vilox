package devicehostroute

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/store"
)

// Engine loss cannot retire a lease. The original route's carrier removal and
// relay producer retirement must both have completed under their own owners.
func (m *Manager) retiredCaptureLease(ctx context.Context, selected Selection, id string) (captureLeaseReceipt, []store.Doc, error) {
	route, closure, rr, cr, err := m.load(ctx, selected.Route.WorkspaceID, selected.Route.RouteID)
	if err != nil {
		return captureLeaseReceipt{}, nil, err
	}
	if route.WorkspaceID != selected.Route.WorkspaceID || route.DeviceID != selected.Route.DeviceID || route.ResourceID != selected.Route.ResourceID || selected.OwnerHash == "" || routeOwner(route) != selected.OwnerHash || route.RelayID == "" || route.State != "closed" || route.ProofRef == "" || closure.Status != "closed" || closure.ProofRef != route.ProofRef {
		return captureLeaseReceipt{}, nil, errors.New("HOST_ROUTE_CAPTURE_ROUTE_RETIREMENT_UNCONFIRMED")
	}
	relay, relayRevision, err := m.relayReceipt(ctx, route)
	if err != nil {
		return captureLeaseReceipt{}, nil, err
	}
	if relay.State != "closed" || relay.ProofRef != relayRetirementProof(route.RelayID, selected.OwnerHash) {
		return captureLeaseReceipt{}, nil, errors.New("HOST_ROUTE_RELAY_RETIREMENT_UNCONFIRMED")
	}
	var receipt captureLeaseReceipt
	lr, err := m.db.GetInWorkspace(ctx, "host_route_relay_lease", id, route.WorkspaceID, &receipt)
	if err != nil {
		return receipt, nil, err
	}
	if id == "" || receipt.ID != id || receipt.RouteID != route.RouteID || receipt.RelayID != route.RelayID || receipt.OwnerHash != selected.OwnerHash {
		return receipt, nil, errors.New("HOST_ROUTE_CAPTURE_LEASE_CHANGED")
	}
	claimed := receipt.State == "claimed" && receipt.ProofRef == "host-route-lease-drained:"+relay.RelayID+":"+id+":"+selected.OwnerHash
	released := receipt.State == "released" && (receipt.ProofRef == "host-route-lease-returned:"+relay.RelayID+":"+id+":"+selected.OwnerHash || receipt.ProofRef == retiredLeaseProof(receipt))
	if !claimed && !released {
		return receipt, nil, errors.New("HOST_ROUTE_CAPTURE_LEASE_UNCONFIRMED")
	}
	docs := []store.Doc{
		{Kind: "host_service_route", ID: route.RouteID, Workspace: route.WorkspaceID, Expected: &rr, ReadOnly: true},
		{Kind: "closure", ID: closure.ResourceID, Workspace: route.WorkspaceID, Expected: &cr, ReadOnly: true},
		{Kind: "host_route_relay", ID: relay.RelayID, Workspace: route.WorkspaceID, Expected: &relayRevision, ReadOnly: true},
		{Kind: "host_route_relay_lease", ID: id, Workspace: route.WorkspaceID, Expected: &lr, ReadOnly: true},
	}
	return receipt, docs, nil
}

func retiredLeaseProof(receipt captureLeaseReceipt) string {
	return "host-route-lease-retired:" + receipt.RelayID + ":" + receipt.ID + ":" + receipt.OwnerHash
}

// retiredCaptureLeaseIdle recognizes the exact terminal route, relay, and
// attachment state after the original Engine exits. A replacement Engine may
// stop source producers, but it must not invent a live relay or reuse its port.
func (m *Manager) retiredCaptureLeaseIdle(ctx context.Context, selected Selection, id string) error {
	route, closure, _, _, err := m.load(ctx, selected.Route.WorkspaceID, selected.Route.RouteID)
	if err != nil {
		return err
	}
	if route.WorkspaceID != selected.Route.WorkspaceID || route.DeviceID != selected.Route.DeviceID ||
		route.ResourceID != selected.Route.ResourceID || selected.OwnerHash == "" ||
		routeOwner(route) != selected.OwnerHash || route.RelayID == "" ||
		route.State != "closed" || route.ProofRef == "" ||
		closure.Status != "closed" || closure.ProofRef != route.ProofRef {
		return errors.New("HOST_ROUTE_CAPTURE_ROUTE_RETIREMENT_UNCONFIRMED")
	}
	relay, _, err := m.relayReceipt(ctx, route)
	if err != nil {
		return err
	}
	if relay.State != "closed" || relay.ProofRef != relayRetirementProof(route.RelayID, selected.OwnerHash) {
		return errors.New("HOST_ROUTE_RELAY_RETIREMENT_UNCONFIRMED")
	}
	if err := m.retiredRelayAttachments(ctx, route); err != nil {
		return err
	}
	var receipt captureLeaseReceipt
	if _, err := m.db.GetInWorkspace(ctx, "host_route_relay_lease", id, route.WorkspaceID, &receipt); err != nil {
		return err
	}
	if id == "" || receipt.ID != id || receipt.RouteID != route.RouteID ||
		receipt.RelayID != route.RelayID || receipt.OwnerHash != selected.OwnerHash ||
		receipt.State != "claimed" && receipt.State != "released" {
		return errors.New("HOST_ROUTE_CAPTURE_LEASE_UNCONFIRMED")
	}
	return nil
}

// Called by ReleaseCaptureLease under the original route lock. This closes the
// historical lease without returning admission to a nonexistent relay.
func (m *Manager) releaseRetiredCaptureLease(ctx context.Context, selected Selection, id string) error {
	receipt, docs, err := m.retiredCaptureLease(ctx, selected, id)
	if err != nil || receipt.State == "released" {
		return err
	}
	receipt.State, receipt.ProofRef = "released", retiredLeaseProof(receipt)
	docs[len(docs)-1].ReadOnly = false
	docs[len(docs)-1].Value = receipt
	return m.db.Batch(ctx, docs, "device.route_capture_lease_retired", id, receipt)
}

// ClosedCaptureLeaseGuards joins the consumer's environment-return transaction
// to the independently retired route, relay and released original lease.
func (m *Manager) ClosedCaptureLeaseGuards(ctx context.Context, selected Selection, id string) ([]store.Doc, error) {
	unlock, err := m.lock(ctx, selected.Route.RouteID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	receipt, docs, err := m.retiredCaptureLease(ctx, selected, id)
	if err != nil {
		return nil, err
	}
	if receipt.State != "released" {
		return nil, errors.New("HOST_ROUTE_CAPTURE_LEASE_UNCONFIRMED")
	}
	return docs, nil
}
