package netplane

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
)

// A missing registry entry proves nothing. Startup recovery publishes a separate
// binding receipt only after the UID singleton excludes the original process.
// Consume that receipt together with the already retired Android VPN and the
// original route's actual close result; never replay capture or business input.
func (n *Netplane) closeRecoveredRunEndpoints(ctx context.Context, workspace, session, device, run, attempt string) error {
	endpoints, err := n.RunEndpoints(ctx, workspace, run, device)
	if err != nil {
		return err
	}
	var failures error
	for _, endpoint := range endpoints {
		if endpoint.SessionID != session || attempt != "" && endpoint.AttemptID != attempt || endpoint.State == "closed" {
			continue
		}
		if endpoint.WorkspaceID != workspace || endpoint.RunID != run || endpoint.DeviceID != device || endpoint.EndpointID == "" || endpoint.AttemptID == "" || endpoint.BindingID == "" {
			return errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
		}
		if n.AndroidCapture == nil {
			return errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
		}
		// A retired host cannot read its old sockets. The native capture owner
		// must still close first, through the same original-ID close operation.
		if err := n.AndroidCapture.CloseAttempt(ctx, workspace, run, endpoint.AttemptID, endpoint.BindingID); err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		failures = errors.Join(failures, n.closeRecoveredAndroidEndpoint(ctx, endpoint))
	}
	return failures
}

func (n *Netplane) closeRecoveredAndroidEndpoint(ctx context.Context, expected contracts.NetworkAttemptEndpoint) error {
	n.mu.Lock()
	endpoint, docs, nativeProof, err := n.recoveredAndroidEndpointProofsLocked(ctx, expected)
	n.mu.Unlock()
	if err != nil {
		return err
	}
	if n.Routes == nil {
		return errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	// Close owns its original intent. An uncertain prior dispatch can only be
	// observed as absent; this call cannot retransmit that mutation.
	closed, err := n.Routes.Close(ctx, endpoint.WorkspaceID, endpoint.RouteID)
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.listeners[endpoint.SessionID] != nil {
		return errors.New("NETWORK_ENDPOINT_RECOVERY_REQUIRES_RETIRED_HOST")
	}
	var route contracts.ProxyRoute
	rr, err := n.DB.GetInWorkspace(ctx, "proxy_route", endpoint.RouteID, endpoint.WorkspaceID, &route)
	if err != nil {
		return err
	}
	var resource contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, endpoint.WorkspaceID, &resource)
	if err != nil || captureHash(route) != captureHash(closed) || route.State != "closed" || route.ProofRef == "" || !proxyroute.OwnsResource(route, resource) || resource.Status != "closed" || resource.ProofRef != route.ProofRef {
		return errors.Join(errors.New("NETWORK_ENDPOINT_ROUTE_NOT_CLOSED"), err)
	}
	// The original route-owner guard was captured before IO. Join it to the
	// final close revision rather than accepting a replacement route's receipt.
	docs[len(docs)-1].Expected = &rr
	docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: endpoint.WorkspaceID, Expected: &cr, ReadOnly: true})
	endpoint.State, endpoint.ClosedAt = "closed", store.Now()
	resource = endpointResource(endpoint)
	resource.Status = "closed"
	transportProof := "host-restarted-transport-closed:" + endpoint.BindingID
	resource.ProofRef = "host-restarted-endpoint-closed:" + endpoint.EndpointID + ":" + transportProof + ":" + nativeProof + ":" + route.ProofRef
	if !endpoint.Delivered {
		endpoint.RetirementStatus, endpoint.RetirementProofRef = "reclaimable", "unexposed-endpoint-closed:"+endpoint.EndpointID
	}
	// The two write placeholders retain the original revisions across route IO.
	docs[0].Value, docs[1].Value = endpoint, resource
	return n.DB.Batch(ctx, docs, "network.endpoint_reconciled", endpoint.EndpointID, map[string]any{"closed": true, "bindingId": endpoint.BindingID, "transportProofRef": transportProof, "nativeProofRef": nativeProof, "routeProofRef": route.ProofRef})
}

func (n *Netplane) recoveredAndroidEndpointProofsLocked(ctx context.Context, expected contracts.NetworkAttemptEndpoint) (contracts.NetworkAttemptEndpoint, []store.Doc, string, error) {
	workspace := expected.WorkspaceID
	var endpoint contracts.NetworkAttemptEndpoint
	er, err := n.DB.GetInWorkspace(ctx, "network_endpoint", expected.EndpointID, workspace, &endpoint)
	if err != nil {
		return endpoint, nil, "", err
	}
	if n.listeners[endpoint.SessionID] != nil || captureHash(endpoint) != captureHash(expected) || endpoint.State != "unresolved" {
		return endpoint, nil, "", errors.New("NETWORK_ENDPOINT_RECOVERY_REQUIRES_RETIRED_HOST")
	}
	var resource contracts.ResourceClosure
	ecr, err := n.DB.GetInWorkspace(ctx, "closure", endpoint.EndpointID, workspace, &resource)
	want := endpointResource(endpoint)
	if err != nil || resource.ResourceID != want.ResourceID || resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || resource.Status != "unresolved" || resource.ProofRef != "" {
		return endpoint, nil, "", errors.Join(errors.New("NETWORK_ENDPOINT_CLOSURE_UNCONFIRMED"), err)
	}
	docs := []store.Doc{{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: workspace, Expected: &er}, {Kind: "closure", ID: endpoint.EndpointID, Workspace: workspace, Expected: &ecr}}
	var session contracts.NetworkSession
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", endpoint.SessionID, workspace, &session)
	if err != nil || session.SessionID != endpoint.SessionID || session.WorkspaceID != workspace || session.DeviceID != endpoint.DeviceID || session.Owner.Kind != "run" || session.Owner.RunID != endpoint.RunID {
		return endpoint, nil, "", errors.Join(errors.New("NETWORK_SESSION_OWNER_CHANGED"), err)
	}
	docs = append(docs, store.Doc{Kind: "network_session", ID: session.SessionID, Workspace: workspace, Expected: &sr, ReadOnly: true})
	var binding contracts.Binding
	br, err := n.DB.GetInWorkspace(ctx, "binding", endpoint.BindingID, workspace, &binding)
	if err != nil || binding.BindingID != endpoint.BindingID || binding.SessionID != endpoint.SessionID || binding.EndpointID != endpoint.EndpointID || binding.AttemptID != endpoint.AttemptID || binding.DeviceID != endpoint.DeviceID || binding.OwnerScope != "run" || binding.OwnerID != endpoint.RunID || binding.State != "sealed" || binding.Ready || binding.ClosedAt == "" {
		return endpoint, nil, "", errors.Join(errors.New("NETWORK_ENDPOINT_BINDING_RETIREMENT_UNCONFIRMED"), err)
	}
	var transport contracts.ResourceClosure
	bcr, err := n.DB.GetInWorkspace(ctx, "closure", binding.BindingID, workspace, &transport)
	want = bindingResource(binding)
	if err != nil || transport.ResourceID != want.ResourceID || transport.Kind != want.Kind || transport.OwnerScope != want.OwnerScope || transport.OwnerID != want.OwnerID || transport.DeviceID != want.DeviceID || transport.Status != "closed" || transport.ProofRef != "host-restarted-transport-closed:"+binding.BindingID {
		return endpoint, nil, "", errors.Join(errors.New("NETWORK_ENDPOINT_BINDING_RETIREMENT_UNCONFIRMED"), err)
	}
	docs = append(docs, store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: workspace, Expected: &br, ReadOnly: true}, store.Doc{Kind: "closure", ID: binding.BindingID, Workspace: workspace, Expected: &bcr, ReadOnly: true})
	if n.AndroidCapture == nil {
		return endpoint, nil, "", errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
	}
	var index androidAttemptCapture
	ir, err := n.DB.GetInWorkspace(ctx, "android_attempt_capture", endpoint.AttemptID, workspace, &index)
	if err != nil {
		return endpoint, nil, "", err
	}
	r, ar, err := n.AndroidCapture.record(ctx, workspace, index.CaptureID)
	if err != nil {
		return endpoint, nil, "", err
	}
	o := r.Ownership
	client := contracts.NetworkEndpointClient{AppID: endpoint.AppID, DefinitionHash: endpoint.DefinitionHash, ClientGeneration: endpoint.ClientGeneration}
	if o != index.Ownership || o.Kind != "attempt" || o.RunID != endpoint.RunID || o.AttemptID != endpoint.AttemptID || o.BindingID != endpoint.BindingID || o.EndpointID != endpoint.EndpointID || o.RouteID != endpoint.RouteID || o.Client != client || r.Capture.SessionID != endpoint.SessionID || r.Capture.Owner.DeviceID != endpoint.DeviceID || r.Device.Platform != "android" || r.Capture.State != "closed" || r.Capture.ProofRef == "" || r.Pending {
		return endpoint, nil, "", errors.New("ANDROID_CAPTURE_RETIREMENT_UNCONFIRMED")
	}
	var native contracts.ResourceClosure
	nr, err := n.DB.GetInWorkspace(ctx, "closure", r.Capture.ResourceID, workspace, &native)
	want = captureResource(r)
	if err != nil || native.ResourceID != want.ResourceID || native.Kind != want.Kind || native.OwnerScope != want.OwnerScope || native.OwnerID != want.OwnerID || native.DeviceID != want.DeviceID || captureHash(native.Metadata) != captureHash(want.Metadata) || native.Status != "closed" || native.ProofRef != r.Capture.ProofRef {
		return endpoint, nil, "", errors.Join(errors.New("ANDROID_CAPTURE_RETIREMENT_UNCONFIRMED"), err)
	}
	docs = append(docs, store.Doc{Kind: "android_attempt_capture", ID: endpoint.AttemptID, Workspace: workspace, Expected: &ir, ReadOnly: true}, store.Doc{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: workspace, Expected: &ar, ReadOnly: true}, store.Doc{Kind: "closure", ID: native.ResourceID, Workspace: workspace, Expected: &nr, ReadOnly: true})
	var route contracts.ProxyRoute
	_, err = n.DB.GetInWorkspace(ctx, "proxy_route", endpoint.RouteID, workspace, &route)
	original := r.Route
	// Only the route lifecycle may have advanced since native admission.
	original.State, original.ProofRef, original.ErrorCode = route.State, route.ProofRef, route.ErrorCode
	original.CloseIntent, original.UpdatedAt = route.CloseIntent, route.UpdatedAt
	if err != nil || route.Platform != "android" || captureHash(route) != captureHash(original) || route.WorkspaceID != workspace || route.SessionID != endpoint.SessionID || route.DeviceID != endpoint.DeviceID || route.RunID != endpoint.RunID || route.AttemptID != endpoint.AttemptID || route.EndpointID != endpoint.EndpointID || route.PlatformIdentityRef != endpoint.PlatformIdentityRef || route.HostAddress != endpoint.HostAddress || route.ProxyAddress != endpoint.ProxyAddress || route.Kind != endpoint.Kind {
		return endpoint, nil, "", errors.Join(errors.New("PROXY_ENDPOINT_OWNER_CHANGED"), err)
	}
	docs = append(docs, store.Doc{Kind: "proxy_route", ID: route.RouteID, Workspace: workspace, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var final contracts.ProxyRoute
		if err := contracts.DecodeJSON(raw, &final); err != nil {
			return err
		}
		original.State, original.ProofRef, original.ErrorCode = final.State, final.ProofRef, final.ErrorCode
		original.CloseIntent, original.UpdatedAt = final.CloseIntent, final.UpdatedAt
		if captureHash(final) != captureHash(original) {
			return errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
		}
		return nil
	}})
	return endpoint, docs, native.ProofRef, nil
}
