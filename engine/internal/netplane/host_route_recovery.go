package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// A retired route cannot resume capture, even if its local listener remains.
// Return only the original, independently closed environment.
func (n *Netplane) resumeRetiredHostRouteRun(ctx context.Context, expected Session, expectedLease hostRouteRun) (Session, error) {
	n.hostRouteMu.Lock()
	defer n.hostRouteMu.Unlock()
	w := expected.WorkspaceID
	var lease hostRouteRun
	lr, err := n.DB.GetInWorkspace(ctx, "host_route_run", expectedLease.ID, w, &lease)
	if err != nil {
		return expected, err
	}
	if lease.LeaseID == "" || lease.State != "retired" {
		return expected, errors.New("HOST_ROUTE_RUN_RETIREMENT_UNCONFIRMED")
	}
	docs, err := n.closedHostRouteResource(ctx, w, hostRouteRunResource(lease))
	if err != nil {
		return expected, err
	}
	_, captureRevision, err := n.hostRouteRecord(ctx, expected)
	if err != nil {
		return expected, err
	}
	captureDocs, err := n.hostRouteProofLocked(ctx, expected)
	if err != nil {
		return expected, err
	}
	captureDocs[0].Expected = &captureRevision
	docs = append(docs, captureDocs...)
	sources, err := n.RunSourceClients(ctx, w, lease.RunID, lease.DeviceID)
	if err != nil {
		return expected, err
	}
	requiredBindings := map[string]struct{}{expected.BindingID: {}}
	for _, source := range sources {
		r, sr, e := n.hostRouteAttempt(ctx, w, source.AttemptID)
		if e != nil {
			return expected, e
		}
		if r.AppID == "" || r.ClientGeneration == "" || r.State != "closed" {
			return expected, errors.New("HOST_ROUTE_CLIENT_RETIREMENT_UNCONFIRMED")
		}
		if r.BindingID != "" {
			requiredBindings[r.BindingID] = struct{}{}
		}
		for _, resource := range []struct{ id, kind string }{{r.SourceID, "host_route_attempt"}, {r.AttemptID + ":worker", "worker_context"}, {r.AttemptID + ":operations", "attempt_operations"}} {
			guards, e := n.closedHostRouteResource(ctx, w, contracts.ResourceClosure{ResourceID: resource.id, Kind: resource.kind, OwnerScope: "attempt", OwnerID: r.AttemptID, DeviceID: r.DeviceID})
			if e != nil {
				return expected, e
			}
			docs = append(docs, guards...)
		}
		docs = append(docs, store.Doc{Kind: "host_route_attempt", ID: r.SourceID, Workspace: w, Expected: &sr, ReadOnly: true})
	}
	// The retired relay cannot serve a provisional manual binding from an
	// interrupted restore. Join the actual local producer before checking
	// the durable binding proofs below.
	n.mu.Lock()
	live := n.listeners[expected.SessionID]
	n.mu.Unlock()
	if live != nil {
		_, err = n.closeSelectedBindings(ctx, live, expected.Owner.RunID, func(b *runtimeBinding) bool {
			return b != nil && !b.Info.Ready && b.Info.SessionID == expected.SessionID &&
				b.Info.DeviceID == expected.DeviceID && b.Info.OwnerScope == "manual" &&
				b.Info.OwnerID == expected.SessionID
		})
		if err != nil {
			return expected, err
		}
	}
	// The original consumer bindings need their own producer proof. A missing
	// registry entry or a route-only source receipt cannot substitute for it.
	pendingBindings, err := n.DB.SessionBindingsForRecovery(ctx, w, expected.SessionID)
	if err != nil {
		return expected, err
	}
	if len(pendingBindings) != 0 {
		return expected, errors.New("HOST_ROUTE_BINDING_RETIREMENT_UNCONFIRMED")
	}
	for id := range requiredBindings {
		var binding contracts.Binding
		br, e := n.DB.GetInWorkspace(ctx, "binding", id, w, &binding)
		if e != nil {
			return expected, e
		}
		if id == "" || binding.State != "sealed" || binding.Ready || binding.ClosedAt == "" {
			return expected, errors.New("HOST_ROUTE_BINDING_RETIREMENT_UNCONFIRMED")
		}
		guards, e := n.closedHostRouteResource(ctx, w, bindingResource(binding))
		if e != nil {
			return expected, e
		}
		docs = append(docs, guards...)
		docs = append(docs, store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: w, Expected: &br, ReadOnly: true})
	}
	if n.HostRoutes == nil {
		return expected, errors.New("HOST_ROUTE_CAPTURE_UNAVAILABLE")
	}
	if err = n.HostRoutes.ReleaseCaptureLease(ctx, lease.Selection, lease.LeaseID, ""); err != nil {
		return expected, err
	}
	leaseDocs, err := n.HostRoutes.ClosedCaptureLeaseGuards(ctx, lease.Selection, lease.LeaseID)
	if err != nil {
		return expected, err
	}
	docs = append(docs, leaseDocs...)
	n.mu.Lock()
	var next Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", expected.SessionID, w, &next)
	if err != nil {
		n.mu.Unlock()
		return expected, err
	}
	l := n.listeners[expected.SessionID]
	if l != nil {
		l.retiring = true
	}
	n.mu.Unlock()
	if l != nil {
		if err = n.stopCapturedSessionHost(ctx, l); err != nil {
			return expected, err
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.listeners[expected.SessionID] != l {
		return expected, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	next.State = "ended"
	next.Owner = contracts.NetworkSessionOwner{Kind: "manual", PrincipalID: sessionPrincipal(next)}
	next.Capture.State, next.Capture.GrantedRunID = "closed", ""
	next.Handover.DefinitionCapture.GrantedRunID = ""
	next.Capture.Facts.ConfiguredScope = contracts.NetworkCaptureScope{}
	next.Capture.Facts.TrafficVerified, next.Capture.Facts.ProxyVerified = false, false
	lease.State = "returned"
	docs = append(docs, store.Doc{Kind: "host_route_run", ID: lease.ID, Workspace: w, Value: lease, Expected: &lr}, store.Doc{Kind: "network_session", ID: next.SessionID, Workspace: w, Value: next, Expected: &sr})
	err = n.DB.Batch(ctx, docs, "network.original_environment_restored", next.SessionID, map[string]any{"hostRouteId": lease.Selection.Route.RouteID, "hostRouteLeaseId": lease.LeaseID, "captureResumed": false})
	if err == nil && l != nil {
		delete(n.listeners, expected.SessionID)
	}
	return next, err
}

func (n *Netplane) closedHostRouteResource(ctx context.Context, workspace string, expected contracts.ResourceClosure) ([]store.Doc, error) {
	var closure contracts.ResourceClosure
	revision, err := n.DB.GetInWorkspace(ctx, "closure", expected.ResourceID, workspace, &closure)
	if err != nil {
		return nil, err
	}
	if closure.Status != "closed" {
		return nil, errors.New("HOST_ROUTE_CAPTURE_PRODUCER_CLOSURE_REQUIRED")
	}
	return []store.Doc{{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Expected: &revision, ReadOnly: true}}, nil
}
