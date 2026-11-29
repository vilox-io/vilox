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
	if lease.ID != expected.SessionID+":"+expected.Owner.RunID || lease.WorkspaceID != w || lease.SessionID != expected.SessionID || lease.DeviceID != expected.DeviceID || lease.RunID != expected.Owner.RunID || lease.LeaseID == "" || lease.LeaseID != expectedLease.LeaseID || lease.Selection.Route.WorkspaceID != w || lease.Selection.Route.DeviceID != expected.DeviceID || lease.Selection.OwnerHash != expectedLease.Selection.OwnerHash || lease.Selection.Route.RouteID != expectedLease.Selection.Route.RouteID || lease.State != "retired" {
		return expected, errors.New("HOST_ROUTE_RUN_RETIREMENT_UNCONFIRMED")
	}
	docs, err := n.closedHostRouteResource(ctx, w, hostRouteRunResource(lease), "host-route-run-producers-retired:"+lease.ID+":"+lease.Selection.OwnerHash)
	if err != nil {
		return expected, err
	}
	capture, captureRevision, err := n.hostRouteRecord(ctx, expected)
	if err != nil {
		return expected, err
	}
	if capture.Selection.OwnerHash != lease.Selection.OwnerHash || capture.Selection.Route.RouteID != lease.Selection.Route.RouteID || capture.ProofRef != "host-route-capture-retired:"+capture.ID+":"+lease.Selection.OwnerHash {
		return expected, errors.New("HOST_ROUTE_CAPTURE_CLOSURE_REQUIRED")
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
	requiredBindings := map[string]string{expected.BindingID: ""}
	for _, source := range sources {
		r, sr, e := n.hostRouteAttempt(ctx, w, source.AttemptID)
		if e != nil {
			return expected, e
		}
		if r.SessionID != lease.SessionID || r.RunID != lease.RunID || r.DeviceID != lease.DeviceID || r.LeaseID != lease.LeaseID || r.RouteID != lease.Selection.Route.RouteID || r.RouteOwnerHash != lease.Selection.OwnerHash || r.Selection.OwnerHash != lease.Selection.OwnerHash || r.Selection.Route.RouteID != lease.Selection.Route.RouteID || r.AppID == "" || r.ClientGeneration == "" || r.DefinitionHash != expected.Owner.DefinitionHash || r.State != "closed" || r.ProofRef != "host-route-attempt-producers-retired:"+r.SourceID+":"+lease.Selection.OwnerHash || r.RetirementStatus != "reclaimable" || r.RetirementInputID == "" || r.RetirementProofRef != "managed-source-client-retired:"+r.RetirementInputID {
			return expected, errors.New("HOST_ROUTE_CLIENT_RETIREMENT_UNCONFIRMED")
		}
		if r.BindingID != "" {
			requiredBindings[r.BindingID] = r.AttemptID
		}
		var input contracts.NativeInput
		ir, e := n.DB.GetInWorkspace(ctx, "input", r.RetirementInputID, w, &input)
		if e != nil {
			return expected, e
		}
		payload, _ := input.Payload.(map[string]any)
		if input.InputID != r.RetirementInputID || input.OwnerID != r.RunID || input.DeviceID != r.DeviceID || input.HoldID != r.ClientGeneration || input.Operation != "terminate" || payload["app"] != r.AppID || !contracts.CompletedInput(input) {
			return expected, errors.New("NETWORK_APP_RETIREMENT_UNCONFIRMED")
		}
		for _, proof := range []struct{ id, kind, ref string }{{r.SourceID, "host_route_attempt", r.ProofRef}, {r.AttemptID + ":worker", "worker_context", ""}, {r.AttemptID + ":operations", "attempt_operations", ""}} {
			guards, e := n.closedHostRouteResource(ctx, w, contracts.ResourceClosure{ResourceID: proof.id, Kind: proof.kind, OwnerScope: "attempt", OwnerID: r.AttemptID, DeviceID: r.DeviceID}, proof.ref)
			if e != nil {
				return expected, e
			}
			docs = append(docs, guards...)
		}
		docs = append(docs, store.Doc{Kind: "host_route_attempt", ID: r.SourceID, Workspace: w, Expected: &sr, ReadOnly: true}, store.Doc{Kind: "input", ID: input.InputID, Workspace: w, Expected: &ir, ReadOnly: true})
	}
	// The retired relay cannot serve a provisional manual binding from an
	// interrupted restore. Join the actual local producer before checking
	// the durable binding proofs below.
	n.mu.Lock()
	live := n.listeners[expected.SessionID]
	if live != nil && !sameSessionControl(live.session, expected) {
		n.mu.Unlock()
		return expected, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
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
	for id, attempt := range requiredBindings {
		var binding contracts.Binding
		br, e := n.DB.GetInWorkspace(ctx, "binding", id, w, &binding)
		if e != nil {
			return expected, e
		}
		if id == "" || binding.BindingID != id || binding.SessionID != expected.SessionID || binding.DeviceID != expected.DeviceID || binding.State != "sealed" || binding.Ready || binding.ClosedAt == "" || attempt != "" && (binding.OwnerScope != "run" || binding.OwnerID != lease.RunID || binding.AttemptID != attempt) {
			return expected, errors.New("HOST_ROUTE_BINDING_RETIREMENT_UNCONFIRMED")
		}
		guards, e := n.closedHostRouteResource(ctx, w, bindingResource(binding), "")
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
	if !sameSessionControl(next, expected) {
		n.mu.Unlock()
		return next, store.ErrConflict
	}
	l := n.listeners[expected.SessionID]
	if l != nil {
		if !sameSessionControl(l.session, expected) {
			n.mu.Unlock()
			return next, errors.New("NETWORK_SESSION_OWNER_CHANGED")
		}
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

func (n *Netplane) closedHostRouteResource(ctx context.Context, workspace string, expected contracts.ResourceClosure, proof string) ([]store.Doc, error) {
	var closure contracts.ResourceClosure
	revision, err := n.DB.GetInWorkspace(ctx, "closure", expected.ResourceID, workspace, &closure)
	if err != nil {
		return nil, err
	}
	if closure.ResourceID != expected.ResourceID || closure.Kind != expected.Kind || closure.OwnerScope != expected.OwnerScope || closure.OwnerID != expected.OwnerID || closure.DeviceID != expected.DeviceID || closure.Status != "closed" || closure.ProofRef == "" || proof != "" && closure.ProofRef != proof {
		return nil, errors.New("HOST_ROUTE_CAPTURE_PRODUCER_CLOSURE_REQUIRED")
	}
	if expected.Kind == "transport_binding" && closure.ProofRef != "sealed-binding:"+expected.ResourceID && closure.ProofRef != "host-restarted-transport-closed:"+expected.ResourceID {
		return nil, errors.New("HOST_ROUTE_BINDING_RETIREMENT_UNCONFIRMED")
	}
	return []store.Doc{{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Expected: &revision, ReadOnly: true}}, nil
}
