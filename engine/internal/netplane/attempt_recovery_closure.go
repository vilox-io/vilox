package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/proxyroute"
	"dev.vilox/engine/internal/store"
)

// recoveredSourceActiveError is a cut failure, not an evidence gap. The source
// record exists and still owns a transport/VPN/listener effect, so the device
// must remain fenced even after the host-owned endpoint route has closed.
type recoveredSourceActiveError struct{ code string }

func (e *recoveredSourceActiveError) Error() string { return e.code }

// A missing registry entry proves nothing. Consume the original binding owner's
// durable retirement receipt together with its actual capture source and the
// original route's close result; never replay capture or business input.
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
		// A retired host cannot read its old sockets. Dispatch closure only to
		// the source actually admitted for this attempt, using its original IDs.
		_, evidenceErr := n.closeAttemptCapture(ctx, workspace, endpoint)
		failures = errors.Join(failures, n.closeRecoveredEndpoint(ctx, endpoint, evidenceErr))
	}
	return failures
}

func (n *Netplane) closeRecoveredEndpoint(ctx context.Context, expected contracts.NetworkAttemptEndpoint, evidenceErr error) error {
	n.mu.Lock()
	endpoint, docs, proofs, sourceEvidenceErr, err := n.recoveredEndpointProofsLocked(ctx, expected)
	n.mu.Unlock()
	if err != nil {
		return err
	}
	evidenceErr = errors.Join(evidenceErr, sourceEvidenceErr)
	if n.Routes == nil {
		return errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	// Close owns its original intent. An uncertain prior dispatch can only be
	// observed as absent; this call cannot retransmit that mutation.
	routeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	closed, err := n.Routes.Close(routeCtx, endpoint.WorkspaceID, endpoint.RouteID)
	cancel()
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
	sourceProof := proofs.source
	if evidenceErr != nil {
		sourceProof = "source-evidence-gap:" + endpoint.EndpointID
		resource.Metadata = map[string]any{"evidenceGap": evidenceErr.Error()}
		resource.Reason = evidenceErr.Error()
	}
	resource.Status = "closed"
	resource.ProofRef = "host-restarted-endpoint-closed:" + endpoint.EndpointID + ":" + proofs.transport + ":" + sourceProof + ":" + route.ProofRef
	if !endpoint.Delivered {
		endpoint.RetirementStatus, endpoint.RetirementProofRef = "reclaimable", "unexposed-endpoint-closed:"+endpoint.EndpointID
	}
	// The two write placeholders retain the original revisions across route IO.
	docs[0].Value, docs[1].Value = endpoint, resource
	return n.DB.Batch(ctx, docs, "network.endpoint_reconciled", endpoint.EndpointID, map[string]any{"closed": true, "bindingId": endpoint.BindingID, "transportProofRef": proofs.transport, "sourceProofRef": proofs.source, "routeProofRef": route.ProofRef})
}

type recoveredEndpointProofs struct {
	transport string
	source    string
}

func (n *Netplane) recoveredEndpointProofsLocked(ctx context.Context, expected contracts.NetworkAttemptEndpoint) (contracts.NetworkAttemptEndpoint, []store.Doc, recoveredEndpointProofs, error, error) {
	workspace := expected.WorkspaceID
	var endpoint contracts.NetworkAttemptEndpoint
	er, err := n.DB.GetInWorkspace(ctx, "network_endpoint", expected.EndpointID, workspace, &endpoint)
	if err != nil {
		return endpoint, nil, recoveredEndpointProofs{}, nil, err
	}
	if n.listeners[endpoint.SessionID] != nil || captureHash(endpoint) != captureHash(expected) || endpoint.State != "unresolved" {
		return endpoint, nil, recoveredEndpointProofs{}, nil, errors.New("NETWORK_ENDPOINT_RECOVERY_REQUIRES_RETIRED_HOST")
	}
	var resource contracts.ResourceClosure
	ecr, err := n.DB.GetInWorkspace(ctx, "closure", endpoint.EndpointID, workspace, &resource)
	want := endpointResource(endpoint)
	if err != nil || resource.ResourceID != want.ResourceID || resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || resource.Status != "unresolved" || resource.ProofRef != "" {
		return endpoint, nil, recoveredEndpointProofs{}, nil, errors.Join(errors.New("NETWORK_ENDPOINT_CLOSURE_UNCONFIRMED"), err)
	}
	docs := []store.Doc{{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: workspace, Expected: &er}, {Kind: "closure", ID: endpoint.EndpointID, Workspace: workspace, Expected: &ecr}}
	var session contracts.NetworkSession
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", endpoint.SessionID, workspace, &session)
	if err != nil || session.SessionID != endpoint.SessionID || session.WorkspaceID != workspace || session.DeviceID != endpoint.DeviceID || session.Owner.Kind != "run" || session.Owner.RunID != endpoint.RunID {
		return endpoint, nil, recoveredEndpointProofs{}, nil, errors.Join(errors.New("NETWORK_SESSION_OWNER_CHANGED"), err)
	}
	docs = append(docs, store.Doc{Kind: "network_session", ID: session.SessionID, Workspace: workspace, Expected: &sr, ReadOnly: true})
	var binding contracts.Binding
	br, err := n.DB.GetInWorkspace(ctx, "binding", endpoint.BindingID, workspace, &binding)
	if err != nil || binding.BindingID != endpoint.BindingID || binding.SessionID != endpoint.SessionID || binding.EndpointID != endpoint.EndpointID || binding.AttemptID != endpoint.AttemptID || binding.DeviceID != endpoint.DeviceID || binding.OwnerScope != "run" || binding.OwnerID != endpoint.RunID || binding.State != "sealed" || binding.Ready || binding.ClosedAt == "" {
		return endpoint, nil, recoveredEndpointProofs{}, nil, errors.Join(errors.New("NETWORK_ENDPOINT_BINDING_RETIREMENT_UNCONFIRMED"), err)
	}
	var transport contracts.ResourceClosure
	bcr, err := n.DB.GetInWorkspace(ctx, "closure", binding.BindingID, workspace, &transport)
	want = bindingResource(binding)
	// Normal producer retirement and host recovery publish the same closed
	// binding obligation. Preserve that owner's original proof, not its origin.
	if err != nil || transport.ResourceID != want.ResourceID || transport.Kind != want.Kind || transport.OwnerScope != want.OwnerScope || transport.OwnerID != want.OwnerID || transport.DeviceID != want.DeviceID || transport.Status != "closed" || transport.ProofRef == "" {
		return endpoint, nil, recoveredEndpointProofs{}, nil, errors.Join(errors.New("NETWORK_ENDPOINT_BINDING_RETIREMENT_UNCONFIRMED"), err)
	}
	docs = append(docs, store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: workspace, Expected: &br, ReadOnly: true}, store.Doc{Kind: "closure", ID: binding.BindingID, Workspace: workspace, Expected: &bcr, ReadOnly: true})
	var route contracts.ProxyRoute
	_, err = n.DB.GetInWorkspace(ctx, "proxy_route", endpoint.RouteID, workspace, &route)
	if err != nil || route.WorkspaceID != workspace || route.SessionID != endpoint.SessionID || route.DeviceID != endpoint.DeviceID || route.RunID != endpoint.RunID || route.AttemptID != endpoint.AttemptID || route.EndpointID != endpoint.EndpointID || route.PlatformIdentityRef != endpoint.PlatformIdentityRef || route.HostAddress != endpoint.HostAddress || route.ProxyAddress != endpoint.ProxyAddress || route.Kind != endpoint.Kind {
		return endpoint, nil, recoveredEndpointProofs{}, nil, errors.Join(errors.New("PROXY_ENDPOINT_OWNER_CHANGED"), err)
	}
	sourceDocs, sourceProof, sourceErr := n.recoveredEndpointSourceProofsLocked(ctx, session, endpoint, route)
	if sourceErr != nil {
		var active *recoveredSourceActiveError
		if errors.As(sourceErr, &active) {
			return endpoint, nil, recoveredEndpointProofs{}, active, nil
		}
		sourceDocs, sourceProof = nil, ""
	}
	docs = append(docs, sourceDocs...)
	original := route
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
	return endpoint, docs, recoveredEndpointProofs{transport: transport.ProofRef, source: sourceProof}, nil, sourceErr
}

// Each source keeps its own terminal predicate. A missing platform index is not
// a proof that a different platform's producer has retired.
func (n *Netplane) recoveredEndpointSourceProofsLocked(ctx context.Context, session Session, endpoint contracts.NetworkAttemptEndpoint, route contracts.ProxyRoute) ([]store.Doc, string, error) {
	workspace := endpoint.WorkspaceID
	if isExplicitProxyCapture(session) {
		return nil, "", nil // The binding and route own this mode's transport.
	}
	if isHostCapture(session) {
		docs, err := n.hostCaptureProofLocked(ctx, session)
		if err != nil {
			return nil, "", err
		}
		r, _, err := n.hostCaptureRecord(ctx, session)
		if err != nil || route.Platform != session.Capture.Facts.Platform {
			return nil, "", errors.Join(errors.New("HOST_CAPTURE_OWNER_CHANGED"), err)
		}
		return docs, r.ProofRef, nil
	}
	switch route.Platform {
	case "android":
		return n.recoveredAndroidSourceProofsLocked(ctx, endpoint, route)
	case "harmony":
		if n.HarmonyCapture == nil {
			return nil, "", errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
		}
		var index struct {
			CaptureID string `json:"captureId"`
			BindingID string `json:"bindingId"`
			RunID     string `json:"runId"`
		}
		ir, err := n.DB.GetInWorkspace(ctx, "harmony_attempt_capture", endpoint.AttemptID, workspace, &index)
		if err != nil {
			return nil, "", err
		}
		r, revision, err := n.HarmonyCapture.record(ctx, workspace, index.CaptureID)
		if err != nil {
			return nil, "", err
		}
		if !r.Closed || r.Pending {
			return nil, "", &recoveredSourceActiveError{code: "HARMONY_CAPTURE_RETIREMENT_UNCONFIRMED"}
		}
		if index.BindingID != endpoint.BindingID || index.RunID != endpoint.RunID || r.BindingID != endpoint.BindingID || r.EndpointID != endpoint.EndpointID || r.RunID != endpoint.RunID || r.AttemptID != endpoint.AttemptID || r.Plan.Owner.NetworkSessionID != endpoint.SessionID || r.Device.DeviceID != endpoint.DeviceID || r.Device.Platform != "harmony" || !r.Closed || r.Pending || r.ProofRef == "" || !sameRecoveredSourceRoute(route, r.Route) {
			return nil, "", errors.New("HARMONY_CAPTURE_RETIREMENT_UNCONFIRMED")
		}
		want := harmonyCaptureResource(r)
		var closure contracts.ResourceClosure
		cr, err := n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, workspace, &closure)
		if err != nil || closure.ResourceID != want.ResourceID || closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || captureHash(closure.Metadata) != captureHash(want.Metadata) || closure.Status != "closed" || closure.ProofRef != r.ProofRef {
			return nil, "", errors.Join(errors.New("HARMONY_CAPTURE_RETIREMENT_UNCONFIRMED"), err)
		}
		return []store.Doc{{Kind: "harmony_attempt_capture", ID: endpoint.AttemptID, Workspace: workspace, Expected: &ir, ReadOnly: true}, {Kind: "harmony_capture", ID: index.CaptureID, Workspace: workspace, Expected: &revision, ReadOnly: true}, {Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Expected: &cr, ReadOnly: true}}, r.ProofRef, nil
	case "ios":
		if n.IOSPacketCapture == nil {
			return nil, "", errors.New("IOS_PACKET_CAPTURE_CLEANUP_REQUIRED")
		}
		var window iosPacketWindow
		windowRev, windowErr := n.DB.GetInWorkspace(ctx, "ios_packet_window", endpoint.AttemptID, workspace, &window)
		if windowErr == nil {
			if window.SessionID != endpoint.SessionID || window.DeviceID != endpoint.DeviceID ||
				window.RunID != endpoint.RunID || window.AttemptID != endpoint.AttemptID ||
				window.BindingID != endpoint.BindingID || window.EndpointID != endpoint.EndpointID ||
				window.State != "closed" || window.ProofRef == "" {
				return nil, "", &recoveredSourceActiveError{code: "IOS_PACKET_CAPTURE_WINDOW_RETIREMENT_UNCONFIRMED"}
			}
			return []store.Doc{{Kind: "ios_packet_window", ID: window.AttemptID, Workspace: workspace, Expected: &windowRev, ReadOnly: true}}, window.ProofRef, nil
		}
		if !errors.Is(windowErr, store.ErrNotFound) {
			return nil, "", windowErr
		}
		var index struct {
			CaptureID string `json:"captureId"`
			BindingID string `json:"bindingId"`
			RunID     string `json:"runId"`
		}
		ir, err := n.DB.GetInWorkspace(ctx, "ios_packet_attempt_capture", endpoint.AttemptID, workspace, &index)
		if err != nil {
			return nil, "", err
		}
		r, revision, err := n.IOSPacketCapture.record(ctx, workspace, index.CaptureID)
		if err != nil {
			return nil, "", err
		}
		if !r.Closed || r.Pending || r.ObservationPending {
			return nil, "", &recoveredSourceActiveError{code: "IOS_PACKET_CAPTURE_RETIREMENT_UNCONFIRMED"}
		}
		if index.BindingID != endpoint.BindingID || index.RunID != endpoint.RunID || r.BindingID != endpoint.BindingID ||
			r.EndpointID != endpoint.EndpointID || r.RunID != endpoint.RunID || r.AttemptID != endpoint.AttemptID ||
			r.Plan.Owner.NetworkSessionID != endpoint.SessionID || r.Device.DeviceID != endpoint.DeviceID ||
			r.Device.Platform != "ios" || !r.Closed || r.Pending || r.ObservationPending || r.ProofRef == "" ||
			!sameRecoveredSourceRoute(route, r.Route) {
			return nil, "", errors.New("IOS_PACKET_CAPTURE_RETIREMENT_UNCONFIRMED")
		}
		want := iosPacketCaptureResource(r)
		var closure contracts.ResourceClosure
		cr, err := n.DB.GetInWorkspace(ctx, "closure", want.ResourceID, workspace, &closure)
		if err != nil || closure.ResourceID != want.ResourceID || closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope ||
			closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || captureHash(closure.Metadata) != captureHash(want.Metadata) ||
			closure.Status != "closed" || closure.ProofRef != r.ProofRef {
			return nil, "", errors.Join(errors.New("IOS_PACKET_CAPTURE_RETIREMENT_UNCONFIRMED"), err)
		}
		return []store.Doc{{Kind: "ios_packet_attempt_capture", ID: endpoint.AttemptID, Workspace: workspace, Expected: &ir, ReadOnly: true},
			{Kind: "ios_packet_capture", ID: index.CaptureID, Workspace: workspace, Expected: &revision, ReadOnly: true},
			{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Expected: &cr, ReadOnly: true}}, r.ProofRef, nil
	default:
		return nil, "", errors.New("NETWORK_ENDPOINT_SOURCE_RETIREMENT_UNCONFIRMED")
	}
}

func sameRecoveredSourceRoute(route, original contracts.ProxyRoute) bool {
	original.State, original.ProofRef, original.ErrorCode = route.State, route.ProofRef, route.ErrorCode
	original.CloseIntent, original.UpdatedAt = route.CloseIntent, route.UpdatedAt
	return captureHash(route) == captureHash(original)
}

func (n *Netplane) recoveredAndroidSourceProofsLocked(ctx context.Context, endpoint contracts.NetworkAttemptEndpoint, route contracts.ProxyRoute) ([]store.Doc, string, error) {
	workspace := endpoint.WorkspaceID
	if n.AndroidCapture == nil {
		return nil, "", errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
	}
	var index androidAttemptCapture
	ir, err := n.DB.GetInWorkspace(ctx, "android_attempt_capture", endpoint.AttemptID, workspace, &index)
	if err != nil {
		return nil, "", err
	}
	r, ar, err := n.AndroidCapture.record(ctx, workspace, index.CaptureID)
	if err != nil {
		return nil, "", err
	}
	o := r.Ownership
	client := contracts.NetworkEndpointClient{AppID: endpoint.AppID, DefinitionHash: endpoint.DefinitionHash, ClientGeneration: endpoint.ClientGeneration}
	if r.Capture.State != "closed" || r.Pending {
		return nil, "", &recoveredSourceActiveError{code: "ANDROID_CAPTURE_RETIREMENT_UNCONFIRMED"}
	}
	if o != index.Ownership || o.Kind != "attempt" || o.RunID != endpoint.RunID || o.AttemptID != endpoint.AttemptID || o.BindingID != endpoint.BindingID || o.EndpointID != endpoint.EndpointID || o.RouteID != endpoint.RouteID || o.Client != client || r.Capture.SessionID != endpoint.SessionID || r.Capture.Owner.DeviceID != endpoint.DeviceID || r.Device.Platform != "android" || r.Capture.ProofRef == "" {
		return nil, "", errors.New("ANDROID_CAPTURE_RETIREMENT_UNCONFIRMED")
	}
	var native contracts.ResourceClosure
	nr, err := n.DB.GetInWorkspace(ctx, "closure", r.Capture.ResourceID, workspace, &native)
	want := captureResource(r)
	if err != nil || native.ResourceID != want.ResourceID || native.Kind != want.Kind || native.OwnerScope != want.OwnerScope || native.OwnerID != want.OwnerID || native.DeviceID != want.DeviceID || captureHash(native.Metadata) != captureHash(want.Metadata) || native.Status != "closed" || native.ProofRef != r.Capture.ProofRef {
		return nil, "", errors.Join(errors.New("ANDROID_CAPTURE_RETIREMENT_UNCONFIRMED"), err)
	}
	docs := []store.Doc{{Kind: "android_attempt_capture", ID: endpoint.AttemptID, Workspace: workspace, Expected: &ir, ReadOnly: true}, store.Doc{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: workspace, Expected: &ar, ReadOnly: true}, store.Doc{Kind: "closure", ID: native.ResourceID, Workspace: workspace, Expected: &nr, ReadOnly: true}}
	if !sameRecoveredSourceRoute(route, r.Route) {
		return nil, "", errors.New("PROXY_ENDPOINT_OWNER_CHANGED")
	}
	return docs, native.ProofRef, nil
}
