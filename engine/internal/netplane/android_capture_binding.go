package netplane

import (
	"context"
	"errors"
	"slices"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// Caller holds n.mu. The global owner row excludes another session or project;
// inventory refreshes cannot overwrite it. All admission guards join the same
// transaction as the native intent, closure, and session claim.
func (s *AndroidCaptureService) prepareLocked(ctx context.Context, p authz.Principal, workspace, sessionID, requestID string, apps []string, dns, underlying string, captureHosts []string, verified contracts.ProxyRoute) (androidCaptureRecord, []store.Doc, error) {
	var r androidCaptureRecord
	if err := s.n.DB.DispatchError(); err != nil {
		return r, nil, err
	}
	var session Session
	sr, err := s.n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
	if err != nil {
		return r, nil, err
	}
	l := s.n.listeners[sessionID]
	if s.n.shuttingDown || !listenerLive(l) || l.captureRestoring || !sameSession(l.session, session) || session.WorkspaceID != workspace || session.SessionID != sessionID || session.DeviceID == "" || session.State != "active" || session.Owner.RunID != "" || sessionPrincipal(session) != p.ID || l.current == nil || l.current.Info.BindingID != session.BindingID || l.current.Info.OwnerScope != "manual" || l.current.Info.OwnerID != sessionID {
		return r, nil, errors.New("ANDROID_CAPTURE_ACTIVE_OWNED_MANUAL_SESSION_REQUIRED")
	}
	previous, err := s.n.androidCaptureProofLocked(ctx, session)
	if err != nil {
		return r, nil, err
	}
	var ws contracts.Workspace
	wr, err := s.n.DB.GetInWorkspace(ctx, "workspace", workspace, workspace, &ws)
	if err != nil {
		return r, nil, err
	}
	if len(apps) == 0 || len(slices.Compact(append([]string(nil), apps...))) != len(apps) {
		return r, nil, errors.New("ANDROID_CAPTURE_APP_SCOPE_REQUIRED")
	}
	for _, app := range apps {
		if app == "" || app != ws.Apps["android"] && !slices.Contains(ws.AllowedApps["android"], app) {
			return r, nil, errors.New("ANDROID_CAPTURE_APP_SCOPE_REQUIRED")
		}
	}
	var device contracts.Device
	_, err = s.n.DB.Get(ctx, "device", session.DeviceID, &device)
	if err != nil {
		return r, nil, err
	}
	preparation, pr, err := s.n.androidSessionCapturePreparation(ctx, session, device)
	if err != nil {
		return r, nil, err
	}
	var route contracts.ProxyRoute
	rr, err := s.n.DB.GetInWorkspace(ctx, "proxy_route", session.RouteID, workspace, &route)
	if err != nil {
		return r, nil, err
	}
	if captureHash(route) != captureHash(verified) || route.RouteID != session.RouteID || route.SessionID != sessionID || route.WorkspaceID != workspace || route.DeviceID != device.DeviceID || route.Platform != "android" || route.RuntimeKind != device.Kind || route.State != "ready" || route.ProofRef == "" || route.StudioInstance != s.config.EngineInstance || route.HostAddress != session.Address || route.EndpointID != "" || route.RunID != "" || route.AttemptID != "" || route.PlatformIdentityRef != device.PlatformIdentityRef || route.BootIdentity != device.BootIdentity {
		return r, nil, errors.New("ANDROID_CAPTURE_EXACT_MANUAL_ROUTE_REQUIRED")
	}
	var closure contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(ctx, "closure", route.ResourceID, workspace, &closure)
	if err != nil {
		return r, nil, err
	}
	if closure.Kind != "proxy_route" || closure.OwnerScope != "manual" || closure.OwnerID != sessionID || closure.DeviceID != device.DeviceID || closure.Status != "pending" || closure.ProofRef != route.ProofRef {
		return r, nil, errors.New("ANDROID_CAPTURE_ROUTE_CLOSURE_CHANGED")
	}
	var binding contracts.Binding
	br, err := s.n.DB.GetInWorkspace(ctx, "binding", session.BindingID, workspace, &binding)
	if err != nil {
		return r, nil, err
	}
	if binding.BindingID != session.BindingID || binding.SessionID != sessionID || binding.DeviceID != device.DeviceID || binding.OwnerScope != "manual" || binding.OwnerID != sessionID || binding.State != "active" || !binding.Ready {
		return r, nil, errors.New("ANDROID_CAPTURE_BINDING_CHANGED")
	}
	source, sourceGuards, err := s.n.captureNativeSource(ctx, workspace, device)
	if err != nil {
		return r, nil, err
	}
	// Keep the earlier ready-preparation checkpoint in the same admission CAS.
	for i := range sourceGuards {
		if sourceGuards[i].ID == preparation.PreparationID {
			sourceGuards[i].Expected = &pr
		}
	}
	admission, err := s.n.androidCaptureSourceGuards(ctx, session, device)
	if err != nil {
		return r, nil, err
	}
	carrierGuards, err := androidCaptureCarrierGuards(ctx, session, device)
	if err != nil {
		return r, nil, err
	}
	sourceGuards = append(sourceGuards, admission...)
	sourceGuards = append(sourceGuards, carrierGuards...)
	process, err := captureNativeProcess(source)
	if err != nil || source.State != "completed" || process.Status == "closed" {
		return r, nil, errors.New("ANDROID_CAPTURE_NATIVE_SOURCE_NOT_READY")
	}
	now, id := store.Now(), store.ID("android_capture")
	owner := contracts.NativeNetworkCaptureOwner{DeviceID: device.DeviceID, PreparationID: source.PreparationID, NetworkSessionID: sessionID, RouteID: route.RouteID, CaptureID: id, Generation: store.ID("capture_generation")}
	q := contracts.NativeNetworkCapturePrepareRequest{Platform: "android", ProtocolVersion: contracts.NativeProtocolVersion, Owner: owner, RequestID: requestID, AppIDs: apps, ProxyAddress: route.ProxyAddress, DnsAddress: dns, CaptureHostAddresses: captureHostAddressesField(captureHosts), UnderlyingNetworkHandle: underlying}
	if err := contracts.Validate("NativeNetworkCapturePrepareRequest", q); err != nil {
		return r, nil, err
	}
	r = androidCaptureRecord{Capture: contracts.AndroidNetworkCapture{CaptureID: id, WorkspaceID: workspace, PrincipalID: p.ID, EngineInstance: s.config.EngineInstance, SessionID: sessionID, BindingID: binding.BindingID, ResourceID: id + ":vpn", State: "preparing", Owner: owner, AppIDs: apps, PrepareRequestID: requestID, EventAfter: "0", EventHigh: "0", CreatedAt: now, UpdatedAt: now}, Device: device, Plan: providers.NetworkCapturePlan{Platform: "android", Owner: owner, AppIDs: apps, ProxyAddress: route.ProxyAddress, DNSAddress: dns, CaptureHostAddresses: slices.Clone(captureHosts), UnderlyingNetworkHandle: underlying}, LastRequestID: requestID, LastKind: "prepare", Pending: true}
	r.Ownership = androidCaptureOwnership{Kind: "manual", BindingID: binding.BindingID, RouteID: route.RouteID}
	r.Route = route
	var deviceOwner androidCaptureOwner
	or, err := s.n.DB.Get(ctx, "android_capture_owner", device.DeviceID, &deviceOwner)
	ownerDoc := store.Doc{Kind: "android_capture_owner", ID: device.DeviceID, Value: androidCaptureOwner{DeviceID: device.DeviceID, CaptureID: id, WorkspaceID: workspace}}
	if errors.Is(err, store.ErrNotFound) {
		ownerDoc.CreateOnly = true
	} else if err != nil {
		return r, nil, err
	} else if deviceOwner.DeviceID != device.DeviceID || deviceOwner.CaptureID != "" || deviceOwner.WorkspaceID != "" {
		return r, nil, errors.New("ANDROID_CAPTURE_DEVICE_BUSY")
	} else {
		ownerDoc.Expected = &or
	}
	session.Capture.Facts.NativeCaptureID = id
	docs := append(previous, store.Doc{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &wr, ReadOnly: true}, store.DeviceBindingGuard(device), store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: workspace, Expected: &br, ReadOnly: true}, store.Doc{Kind: "proxy_route", ID: route.RouteID, Workspace: workspace, Expected: &rr, ReadOnly: true}, store.Doc{Kind: "closure", ID: route.ResourceID, Workspace: workspace, Expected: &cr, ReadOnly: true}, store.Doc{Kind: "network_session", ID: sessionID, Workspace: workspace, Expected: &sr, Value: session}, store.Doc{Kind: "android_capture", ID: id, Workspace: workspace, Value: r, CreateOnly: true}, store.Doc{Kind: "closure", ID: r.Capture.ResourceID, Workspace: workspace, Value: captureResource(r), CreateOnly: true}, ownerDoc)
	docs = append(docs, sourceGuards...)
	return r, docs, nil
}

// A device owner blocks only while its capture record is live. A closed or
// missing capture releases the stale owner in the same admission CAS.
func (n *Netplane) androidCaptureAdmissionLocked(ctx context.Context, session Session) ([]store.Doc, error) {
	var owner androidCaptureOwner
	or, err := n.DB.Get(ctx, "android_capture_owner", session.DeviceID, &owner)
	guards := []store.Doc{}
	if errors.Is(err, store.ErrNotFound) {
		if n.AndroidCapture != nil && session.DeviceID != "" {
			guards = append(guards, store.Doc{Kind: "android_capture_owner", ID: session.DeviceID, Value: androidCaptureOwner{DeviceID: session.DeviceID}, CreateOnly: true})
		}
	} else if err != nil {
		return nil, err
	} else {
		if owner.DeviceID != session.DeviceID || owner.CaptureID == "" && owner.WorkspaceID != "" {
			return nil, errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED")
		}
		if owner.CaptureID != "" {
			var capture androidCaptureRecord
			_, err := n.DB.GetInWorkspace(ctx, "android_capture", owner.CaptureID, owner.WorkspaceID, &capture)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			if err == nil && capture.Capture.State != "closed" {
				return nil, errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
			}
			guards = append(guards, store.Doc{Kind: "android_capture_owner", ID: session.DeviceID, Value: androidCaptureOwner{DeviceID: session.DeviceID}, Expected: &or})
		} else {
			guards = append(guards, store.Doc{Kind: "android_capture_owner", ID: session.DeviceID, Expected: &or, ReadOnly: true})
		}
	}
	proof, err := n.androidCaptureProofLocked(ctx, session)
	return append(guards, proof...), err
}

// Closing an old, proven capture's listener does not mutate another session's
// newly claimed device owner. Admission and cleanup therefore use separate
// guards while sharing the exact original capture/closure proof check.
func (n *Netplane) androidCaptureProofLocked(ctx context.Context, session Session) ([]store.Doc, error) {
	if session.Capture.Facts.Platform != "android" || session.Capture.Facts.NativeCaptureID == "" {
		return nil, nil
	}
	if n.AndroidCapture == nil {
		return nil, errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
	}
	r, revision, err := n.AndroidCapture.record(ctx, session.WorkspaceID, session.Capture.Facts.NativeCaptureID)
	if err != nil {
		return nil, err
	}
	var closure contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", r.Capture.ResourceID, session.WorkspaceID, &closure)
	if err != nil {
		return nil, err
	}
	if r.Ownership.Kind != "manual" || r.Capture.SessionID != session.SessionID || r.Capture.Owner.DeviceID != session.DeviceID || r.Capture.State != "closed" || r.Capture.ProofRef == "" || closure.Kind != "android_vpn_capture" || closure.OwnerScope != "manual" || closure.OwnerID != session.SessionID || closure.DeviceID != session.DeviceID || closure.Status != "closed" || closure.ProofRef != r.Capture.ProofRef {
		return nil, errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
	}
	return []store.Doc{{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: session.WorkspaceID, Expected: &revision, ReadOnly: true}, {Kind: "closure", ID: closure.ResourceID, Workspace: session.WorkspaceID, Expected: &cr, ReadOnly: true}}, nil
}

func (s *AndroidCaptureService) operationGuardsLocked(ctx context.Context, r androidCaptureRecord, stopping bool) ([]store.Doc, error) {
	c := r.Capture
	var owner androidCaptureOwner
	or, err := s.n.DB.Get(ctx, "android_capture_owner", c.Owner.DeviceID, &owner)
	if err != nil {
		return nil, err
	}
	if owner.DeviceID != c.Owner.DeviceID || owner.CaptureID != c.CaptureID || owner.WorkspaceID != c.WorkspaceID {
		return nil, errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED")
	}
	var resource contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(ctx, "closure", c.ResourceID, c.WorkspaceID, &resource)
	if err != nil {
		return nil, err
	}
	want := captureResource(r)
	if resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata) || resource.Status == "closed" {
		return nil, errors.New("ANDROID_CAPTURE_CLOSURE_OWNER_CHANGED")
	}
	docs := []store.Doc{{Kind: "android_capture_owner", ID: owner.DeviceID, Expected: &or, ReadOnly: true}, {Kind: "closure", ID: c.ResourceID, Workspace: c.WorkspaceID, Expected: &cr, ReadOnly: true}}
	if r.Ownership.Kind == "attempt" {
		guards, err := s.attemptGuardsLocked(ctx, r, stopping)
		return append(docs, guards...), err
	}
	sourceGuards, err := s.n.captureNativeOwnerGuards(ctx, c.WorkspaceID, r.Device, r.Plan.Owner)
	if err != nil {
		return nil, err
	}
	docs = append(docs, sourceGuards...)
	var session Session
	sr, err := s.n.DB.GetInWorkspace(ctx, "network_session", c.SessionID, c.WorkspaceID, &session)
	if err != nil {
		return nil, err
	}
	if session.Capture.Facts.NativeCaptureID != c.CaptureID || session.DeviceID != c.Owner.DeviceID || session.RouteID != c.Owner.RouteID || session.Owner.RunID != "" || sessionPrincipal(session) != c.PrincipalID {
		return nil, errors.New("ANDROID_CAPTURE_SESSION_OWNER_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "network_session", ID: c.SessionID, Workspace: c.WorkspaceID, Expected: &sr, ReadOnly: true})
	if stopping {
		return docs, nil
	}
	if session.Capture.Grant.ScopeHash == "" {
		return nil, errors.New("ANDROID_CAPTURE_SOURCE_APPROVAL_REQUIRED")
	}
	l := s.n.listeners[c.SessionID]
	if s.n.shuttingDown || session.State != "active" || !listenerLive(l) || l.captureRestoring || !sameSession(l.session, session) {
		return nil, errors.New("ANDROID_CAPTURE_ACTIVE_OWNED_MANUAL_SESSION_REQUIRED")
	}
	var device contracts.Device
	_, err = s.n.DB.Get(ctx, "device", c.Owner.DeviceID, &device)
	if err != nil {
		return nil, err
	}
	if device.Platform != r.Device.Platform || device.Kind != r.Device.Kind || device.DeviceID != r.Device.DeviceID || device.PlatformIdentityRef != r.Device.PlatformIdentityRef || device.BootIdentity != r.Device.BootIdentity || device.Fenced {
		return nil, errors.New("ANDROID_CAPTURE_PREPARATION_CHANGED")
	}
	if device.Presence.Status != "present" {
		return nil, errCaptureControlSourceUnavailable
	}
	sourceAdmission, err := s.n.androidCaptureSourceGuards(ctx, session, device)
	if err != nil {
		return nil, err
	}
	docs = append(docs, sourceAdmission...)
	var ws contracts.Workspace
	wr, err := s.n.DB.GetInWorkspace(ctx, "workspace", c.WorkspaceID, c.WorkspaceID, &ws)
	if err != nil {
		return nil, err
	}
	for _, app := range c.AppIDs {
		if ws.Apps["android"] != app && !slices.Contains(ws.AllowedApps["android"], app) {
			return nil, errors.New("ANDROID_CAPTURE_APP_SCOPE_REQUIRED")
		}
	}
	routeGuards, err := s.captureRouteGuards(ctx, r)
	if err != nil {
		return nil, err
	}
	docs = append(docs, routeGuards...)
	docs = append(docs, store.DeviceBindingGuard(device), store.Doc{Kind: "workspace", ID: c.WorkspaceID, Workspace: c.WorkspaceID, Expected: &wr, ReadOnly: true})
	return docs, nil
}
