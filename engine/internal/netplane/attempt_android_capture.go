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

// Routing comes from the admitted attempt configuration, never an old manual
// capture or an assumed public resolver/network handle.
type AndroidAttemptCaptureRouting struct {
	DeviceID                string
	PreparationID           string
	DNSAddress              string
	UnderlyingNetworkHandle string
}

type androidAttemptCapture struct {
	CaptureID string                  `json:"captureId"`
	Ownership androidCaptureOwnership `json:"ownership"`
}

func (s *AndroidCaptureService) attemptRecord(ctx context.Context, workspace, run, attempt, binding string) (androidCaptureRecord, error) {
	var index androidAttemptCapture
	_, err := s.n.DB.GetInWorkspace(ctx, "android_attempt_capture", attempt, workspace, &index)
	if err != nil {
		return androidCaptureRecord{}, err
	}
	r, _, err := s.record(ctx, workspace, index.CaptureID)
	if errors.Is(err, store.ErrNotFound) {
		err = errors.New("ANDROID_CAPTURE_ATTEMPT_RECORD_MISSING")
	}
	if err == nil && (index.Ownership != r.Ownership || r.Ownership.Kind != "attempt" || r.Ownership.RunID != run || r.Ownership.AttemptID != attempt || r.Ownership.BindingID != binding) {
		err = errors.New("ANDROID_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	return r, err
}

// StartAttempt is called after binding activation and before Worker admission.
// Reentry observes the originally admitted operation. It never replays one.
func (s *AndroidCaptureService) StartAttempt(ctx context.Context, workspace, run, attempt, bindingID string, routing AndroidAttemptCaptureRouting) (contracts.AndroidNetworkCapture, error) {
	if workspace == "" || run == "" || attempt == "" || bindingID == "" {
		return contracts.AndroidNetworkCapture{}, errors.New("ANDROID_CAPTURE_ATTEMPT_OWNER_REQUIRED")
	}
	r, err := s.attemptRecord(ctx, workspace, run, attempt, bindingID)
	if err == nil {
		return s.resumeAttemptStart(ctx, r, routing)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return r.Capture, err
	}
	verified, err := s.verifyAttemptRoute(ctx, workspace, bindingID)
	if err != nil {
		return r.Capture, err
	}
	var session Session
	if _, err = s.n.DB.GetInWorkspace(ctx, "network_session", verified.SessionID, workspace, &session); err != nil {
		return r.Capture, err
	}
	ctx, _, err = s.n.proveAndroidCaptureCarrier(ctx, session)
	if err != nil {
		return r.Capture, err
	}
	s.n.mu.Lock()
	// Recheck after the route probe: another caller may already have admitted
	// this attempt. Its existence permits only an original-ID status read.
	r, err = s.attemptRecord(ctx, workspace, run, attempt, bindingID)
	admitted := false
	if errors.Is(err, store.ErrNotFound) {
		r, err = s.prepareAttemptLocked(ctx, workspace, run, attempt, bindingID, routing, verified)
		admitted = err == nil
	}
	s.n.mu.Unlock()
	if err != nil {
		return r.Capture, err
	}
	if !admitted {
		return s.resumeAttemptStart(ctx, r, routing)
	}
	q := contracts.NativeNetworkCapturePrepareRequest{Platform: "android", ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: r.LastRequestID, AppIDs: r.Plan.AppIDs, ProxyAddress: r.Plan.ProxyAddress, DnsAddress: r.Plan.DNSAddress, CaptureHostAddresses: captureHostAddressesField(r.Plan.CaptureHostAddresses), UnderlyingNetworkHandle: r.Plan.UnderlyingNetworkHandle}
	result, callErr := s.config.Adapter.NetworkCapturePrepare(ctx, r.Device, q)
	c, err := s.receive(ctx, r, 1, result, callErr)
	if err != nil {
		return c, err
	}
	return s.startPreparedAttempt(ctx, workspace, run, attempt, bindingID)
}

func (s *AndroidCaptureService) resumeAttemptStart(ctx context.Context, r androidCaptureRecord, routing AndroidAttemptCaptureRouting) (contracts.AndroidNetworkCapture, error) {
	if routing.DeviceID != r.Device.DeviceID || routing.PreparationID != r.Plan.Owner.PreparationID || routing.DNSAddress != r.Plan.DNSAddress || routing.UnderlyingNetworkHandle != r.Plan.UnderlyingNetworkHandle {
		return r.Capture, errors.New("ANDROID_CAPTURE_ATTEMPT_ROUTING_CHANGED")
	}
	if r.Capture.State == "closed" || r.Capture.StopIntent.RequestID != "" {
		return r.Capture, errors.New("ANDROID_CAPTURE_ATTEMPT_RETIRED")
	}
	s.n.mu.Lock()
	_, err := s.attemptGuardsLocked(ctx, r, false)
	s.n.mu.Unlock()
	if err != nil {
		return r.Capture, err
	}
	if _, err := s.waitStatus(ctx, r.Capture.WorkspaceID, r.Capture.CaptureID, r.LastRequestID); err != nil {
		return r.Capture, err
	}
	return s.startPreparedAttempt(ctx, r.Capture.WorkspaceID, r.Ownership.RunID, r.Ownership.AttemptID, r.Capture.BindingID)
}

func (s *AndroidCaptureService) verifyAttemptRoute(ctx context.Context, workspace, bindingID string) (contracts.ProxyRoute, error) {
	var binding contracts.Binding
	if _, err := s.n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return contracts.ProxyRoute{}, err
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := s.n.DB.GetInWorkspace(ctx, "network_endpoint", binding.EndpointID, workspace, &endpoint); err != nil {
		return contracts.ProxyRoute{}, err
	}
	if s.n.Routes == nil {
		return contracts.ProxyRoute{}, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	return s.n.Routes.GetReady(ctx, workspace, endpoint.RouteID, binding.DeviceID)
}

func (s *AndroidCaptureService) startPreparedAttempt(ctx context.Context, workspace, run, attempt, binding string) (contracts.AndroidNetworkCapture, error) {
	s.n.mu.Lock()
	r, err := s.attemptRecord(ctx, workspace, run, attempt, binding)
	if err == nil {
		_, err = s.attemptGuardsLocked(ctx, r, false)
	}
	s.n.mu.Unlock()
	if err != nil {
		return r.Capture, err
	}
	if r.Pending || r.Capture.ErrorCode != "" || r.Capture.NativeResult.Error != "" {
		return r.Capture, errors.New("ANDROID_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if r.Capture.State == "running" {
		return r.Capture, attemptRunning(r.Capture)
	}
	if r.Capture.State == "consent_required" || r.Capture.State == "consent_denied" {
		return r.Capture, errors.New("ANDROID_CAPTURE_CONSENT_REQUIRED")
	}
	if r.Capture.State != "prepared" {
		return r.Capture, errors.New("ANDROID_CAPTURE_STATE_INVALID")
	}
	c, err := s.mutate(ctx, authz.Principal{}, workspace, r.Capture.CaptureID, store.ID("capture_start"), "start", 0, true)
	if err == nil {
		err = attemptRunning(c)
	}
	return c, err
}

func attemptRunning(c contracts.AndroidNetworkCapture) error {
	native := c.NativeResult
	if c.State != "running" || c.ErrorCode != "" || native.State != "active" || !native.AppScopeApplied || native.Error != "" || native.Operation.Kind != "start" || native.Operation.State != "completed" {
		return errors.New("ANDROID_CAPTURE_NOT_RUNNING")
	}
	// A page can observe new traffic while draining the active receipt. The
	// receipt owns a finite prefix; the live journal need not become idle.
	activeThrough, activeErr := captureSequence(native.EventHighWatermark)
	after, afterErr := captureSequence(c.EventAfter)
	high, highErr := captureSequence(c.EventHigh)
	if activeErr != nil || afterErr != nil || highErr != nil || activeThrough == 0 || after < activeThrough || after > high {
		return errors.New("ANDROID_CAPTURE_NOT_RUNNING")
	}
	return nil
}

// The exact endpoint owns this index independently of the reusable manual
// session. A subsequent attempt cannot overwrite it or borrow its proof.
func (s *AndroidCaptureService) prepareAttemptLocked(ctx context.Context, workspace, run, attempt, bindingID string, routing AndroidAttemptCaptureRouting, verified contracts.ProxyRoute) (androidCaptureRecord, error) {
	var r androidCaptureRecord
	if err := s.n.DB.DispatchError(); err != nil {
		return r, err
	}
	var binding contracts.Binding
	if _, err := s.n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return r, err
	}
	var endpoint contracts.NetworkAttemptEndpoint
	if _, err := s.n.DB.GetInWorkspace(ctx, "network_endpoint", binding.EndpointID, workspace, &endpoint); err != nil {
		return r, err
	}
	var session Session
	if _, err := s.n.DB.GetInWorkspace(ctx, "network_session", binding.SessionID, workspace, &session); err != nil {
		return r, err
	}
	var device contracts.Device
	if _, err := s.n.DB.Get(ctx, "device", binding.DeviceID, &device); err != nil {
		return r, err
	}
	if routing.DeviceID != device.DeviceID || routing.PreparationID == "" {
		return r, errors.New("ANDROID_CAPTURE_ROUTING_DEVICE_CHANGED")
	}
	captureHosts, err := s.n.captureHostAddresses(ctx, workspace, device)
	if err != nil {
		return r, err
	}
	var route contracts.ProxyRoute
	if _, err := s.n.DB.GetInWorkspace(ctx, "proxy_route", endpoint.RouteID, workspace, &route); err != nil {
		return r, err
	}
	if captureHash(route) != captureHash(verified) || route.ConnectionGeneration != device.ConnectionGeneration || route.DebugTarget != device.DebugTarget {
		return r, errors.New("ANDROID_CAPTURE_ROUTE_CHANGED")
	}
	id, requestID, now := store.ID("android_capture"), store.ID("capture_prepare"), store.Now()
	source, _, err := s.n.captureNativeSource(ctx, workspace, device)
	if err != nil {
		return r, err
	}
	carrierGuards, err := androidCaptureCarrierGuards(ctx, session, device)
	if err != nil {
		return r, err
	}
	process, err := captureNativeProcess(source)
	if err != nil || source.State != "completed" || process.Status == "closed" || routing.PreparationID != source.PreparationID {
		return r, errors.New("ANDROID_CAPTURE_NATIVE_SOURCE_NOT_READY")
	}
	owner := contracts.NativeNetworkCaptureOwner{DeviceID: device.DeviceID, PreparationID: source.PreparationID, NetworkSessionID: session.SessionID, RouteID: route.RouteID, CaptureID: id, Generation: store.ID("capture_generation")}
	apps := []string{endpoint.AppID}
	q := contracts.NativeNetworkCapturePrepareRequest{Platform: "android", ProtocolVersion: contracts.NativeProtocolVersion, Owner: owner, RequestID: requestID, AppIDs: apps, ProxyAddress: route.ProxyAddress, DnsAddress: routing.DNSAddress, CaptureHostAddresses: captureHostAddressesField(captureHosts), UnderlyingNetworkHandle: routing.UnderlyingNetworkHandle}
	if err := contracts.Validate("NativeNetworkCapturePrepareRequest", q); err != nil {
		return r, err
	}
	r = androidCaptureRecord{Capture: contracts.AndroidNetworkCapture{CaptureID: id, WorkspaceID: workspace, PrincipalID: sessionPrincipal(session), EngineInstance: s.config.EngineInstance, SessionID: session.SessionID, BindingID: bindingID, ResourceID: id + ":vpn", State: "preparing", Owner: owner, AppIDs: apps, PrepareRequestID: requestID, EventAfter: "0", EventHigh: "0", CreatedAt: now, UpdatedAt: now}, Ownership: androidCaptureOwnership{Kind: "attempt", RunID: run, AttemptID: attempt, EndpointID: endpoint.EndpointID, BindingID: bindingID, RouteID: route.RouteID, Client: contracts.NetworkEndpointClient{AppID: endpoint.AppID, DefinitionHash: endpoint.DefinitionHash, ClientGeneration: endpoint.ClientGeneration}}, Device: device, Route: route, Plan: providers.NetworkCapturePlan{Platform: "android", Owner: owner, AppIDs: apps, ProxyAddress: route.ProxyAddress, DNSAddress: routing.DNSAddress, CaptureHostAddresses: slices.Clone(captureHosts), UnderlyingNetworkHandle: routing.UnderlyingNetworkHandle}, LastRequestID: requestID, LastKind: "prepare", Pending: true}
	if !validCaptureOwnership(r) || contracts.Validate("AndroidNetworkCapture", r.Capture) != nil {
		return r, errors.New("ANDROID_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	docs, err := s.attemptGuardsLocked(ctx, r, false)
	if err != nil {
		return r, err
	}
	var current androidCaptureOwner
	or, err := s.n.DB.Get(ctx, "android_capture_owner", device.DeviceID, &current)
	ownerDoc := store.Doc{Kind: "android_capture_owner", ID: device.DeviceID, Value: androidCaptureOwner{DeviceID: device.DeviceID, CaptureID: id, WorkspaceID: workspace}}
	if errors.Is(err, store.ErrNotFound) {
		ownerDoc.CreateOnly = true
	} else if err != nil {
		return r, err
	} else if current.DeviceID != device.DeviceID || current.CaptureID != "" || current.WorkspaceID != "" {
		return r, errors.New("ANDROID_CAPTURE_DEVICE_BUSY")
	} else {
		ownerDoc.Expected = &or
	}
	docs = append(docs, carrierGuards...)
	docs = append(docs, ownerDoc,
		store.Doc{Kind: "android_attempt_capture", ID: attempt, Workspace: workspace, Value: androidAttemptCapture{CaptureID: id, Ownership: r.Ownership}, CreateOnly: true},
		store.Doc{Kind: "android_capture", ID: id, Workspace: workspace, Value: r, CreateOnly: true},
		store.Doc{Kind: "closure", ID: r.Capture.ResourceID, Workspace: workspace, Value: captureResource(r), CreateOnly: true},
		captureRequestDoc(r, requestID, "prepare", captureHash([]any{r.Ownership, routing, captureHosts})))
	docs = append(docs, captureRootSourceDoc(session, binding, id, owner.Generation, store.NetworkSourceAndroidNative))
	return r, s.n.DB.Batch(ctx, docs, "network.android_capture_prepare_intent", bindingID, captureEvent(r))
}

func (s *AndroidCaptureService) attemptGuardsLocked(ctx context.Context, r androidCaptureRecord, stopping bool) ([]store.Doc, error) {
	c, o := r.Capture, r.Ownership
	var endpoint contracts.NetworkAttemptEndpoint
	er, err := s.n.DB.GetInWorkspace(ctx, "network_endpoint", o.EndpointID, c.WorkspaceID, &endpoint)
	if err != nil {
		return nil, err
	}
	if endpoint.EndpointID != o.EndpointID || endpoint.WorkspaceID != c.WorkspaceID || endpoint.RunID != o.RunID || endpoint.AttemptID != o.AttemptID || endpoint.BindingID != c.BindingID || endpoint.SessionID != c.SessionID || endpoint.DeviceID != c.Owner.DeviceID || endpoint.RouteID != c.Owner.RouteID || endpoint.HostAddress != r.Route.HostAddress || endpoint.ProxyAddress != r.Plan.ProxyAddress || endpoint.AppID != o.Client.AppID || endpoint.DefinitionHash != o.Client.DefinitionHash || endpoint.ClientGeneration != o.Client.ClientGeneration {
		return nil, errors.New("ANDROID_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	var binding contracts.Binding
	br, err := s.n.DB.GetInWorkspace(ctx, "binding", c.BindingID, c.WorkspaceID, &binding)
	if err != nil {
		return nil, err
	}
	if binding.BindingID != c.BindingID || binding.DeviceID != c.Owner.DeviceID || binding.SessionID != c.SessionID || binding.OwnerScope != "run" || binding.OwnerID != o.RunID || binding.AttemptID != o.AttemptID || binding.EndpointID != o.EndpointID {
		return nil, errors.New("ANDROID_CAPTURE_BINDING_CHANGED")
	}
	var session Session
	sr, err := s.n.DB.GetInWorkspace(ctx, "network_session", c.SessionID, c.WorkspaceID, &session)
	if err != nil {
		return nil, err
	}
	if session.SessionID != c.SessionID || session.DeviceID != c.Owner.DeviceID || session.Owner.RunID != o.RunID || sessionPrincipal(session) != c.PrincipalID {
		return nil, errors.New("ANDROID_CAPTURE_SESSION_OWNER_CHANGED")
	}
	docs := []store.Doc{{Kind: "network_endpoint", ID: o.EndpointID, Workspace: c.WorkspaceID, Expected: &er, ReadOnly: true}, {Kind: "binding", ID: c.BindingID, Workspace: c.WorkspaceID, Expected: &br, ReadOnly: true}, {Kind: "network_session", ID: c.SessionID, Workspace: c.WorkspaceID, Expected: &sr, ReadOnly: true}}
	sourceGuards, err := s.n.captureNativeOwnerGuards(ctx, c.WorkspaceID, r.Device, r.Plan.Owner)
	if err != nil {
		return nil, err
	}
	docs = append(docs, sourceGuards...)
	if stopping {
		return docs, nil
	}
	var attempt contracts.Attempt
	ar, err := s.n.DB.GetInWorkspace(ctx, "attempt", o.AttemptID, c.WorkspaceID, &attempt)
	if err != nil {
		return nil, err
	}
	if attempt.AttemptID != o.AttemptID || attempt.RunID != o.RunID || attempt.DeviceID != c.Owner.DeviceID || attempt.DefinitionHash != o.Client.DefinitionHash || attempt.Lifecycle != "running" || attempt.SealedAt != "" || attempt.BindingID != "" && attempt.BindingID != c.BindingID {
		return nil, errors.New("ANDROID_CAPTURE_ATTEMPT_SEALED")
	}
	var run contracts.Run
	_, err = s.n.DB.GetInWorkspace(ctx, "run", o.RunID, c.WorkspaceID, &run)
	if err != nil {
		return nil, err
	}
	if session.Capture.GrantedRunID != o.RunID || session.Capture.Scope.Authority.Kind != "definition" || session.Capture.Scope.Authority.DefinitionHash != o.Client.DefinitionHash || session.Capture.Grant.ScopeHash == "" || run.RunID != o.RunID || run.WorkspaceID != c.WorkspaceID || run.DefinitionHash != o.Client.DefinitionHash || run.Lifecycle != "running" || run.SealedAt != "" || !slices.Contains(run.DeviceIDs, c.Owner.DeviceID) || run.CancelRequested || slices.Contains(run.CancelledDeviceIDs, c.Owner.DeviceID) {
		return nil, errors.New("ATTEMPT_CANCELLED")
	}
	docs = append(docs, store.Doc{Kind: "attempt", ID: o.AttemptID, Workspace: c.WorkspaceID, Expected: &ar, ReadOnly: true}, runAttemptAdmissionGuard(run, c.Owner.DeviceID, c.SessionID))
	l := s.n.listeners[c.SessionID]
	if s.n.shuttingDown || !listenerLive(l) || !sameSession(l.session, session) || session.State != "paused" || endpoint.State != "active" || binding.State != "active" || !binding.Ready || c.EngineInstance != s.config.EngineInstance {
		return nil, errors.New("ANDROID_CAPTURE_ACTIVE_ATTEMPT_REQUIRED")
	}
	e := l.endpoints[o.AttemptID]
	if e == nil || e.closing || e.info.EndpointID != o.EndpointID || e.current == nil || e.current.Info.BindingID != c.BindingID {
		return nil, errors.New("ANDROID_CAPTURE_ACTIVE_ATTEMPT_REQUIRED")
	}
	var device contracts.Device
	_, err = s.n.DB.Get(ctx, "device", c.Owner.DeviceID, &device)
	if err != nil {
		return nil, err
	}
	if device.Platform != "android" || device.DeviceID != r.Device.DeviceID || device.PlatformIdentityRef != r.Device.PlatformIdentityRef || device.BootIdentity != r.Device.BootIdentity || device.Fenced {
		return nil, errors.New("ANDROID_CAPTURE_PREPARATION_CHANGED")
	}
	if device.Presence.Status != "present" {
		return nil, errCaptureControlSourceUnavailable
	}
	var preparation contracts.PreparationRecord
	pr, err := s.n.DB.GetInWorkspace(ctx, "preparation", device.PreparationID, c.WorkspaceID, &preparation)
	if err != nil {
		return nil, err
	}
	prepared := preparation.CandidateDevice
	if preparation.State != "completed" || preparation.PreparationID != device.PreparationID || preparation.WorkspaceID != c.WorkspaceID || preparation.DeviceID != device.DeviceID || prepared.DeviceID != device.DeviceID || prepared.PreparationID != device.PreparationID || prepared.PlatformIdentityRef != device.PlatformIdentityRef || prepared.BootIdentity != device.BootIdentity || prepared.ConnectionGeneration != device.ConnectionGeneration || prepared.DebugTarget != device.DebugTarget {
		return nil, errors.New("ANDROID_CAPTURE_PREPARATION_CHANGED")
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
	if o.Client.AppID != ws.Apps["android"] && !slices.Contains(ws.AllowedApps["android"], o.Client.AppID) {
		return nil, errors.New("ANDROID_CAPTURE_APP_SCOPE_REQUIRED")
	}
	if r.Route.Platform != "android" || r.Route.RuntimeKind != device.Kind || r.Route.StudioInstance != s.config.EngineInstance || r.Route.PlatformIdentityRef != device.PlatformIdentityRef || r.Route.DebugTarget != r.Device.DebugTarget || r.Route.BootIdentity != device.BootIdentity || r.Route.ConnectionGeneration != r.Device.ConnectionGeneration {
		return nil, errors.New("ANDROID_CAPTURE_EXACT_ATTEMPT_ROUTE_REQUIRED")
	}
	guards, err := s.captureRouteGuards(ctx, r)
	return append(docs, append(guards, store.DeviceBindingGuard(device), store.Doc{Kind: "preparation", ID: device.PreparationID, Workspace: c.WorkspaceID, Expected: &pr, ReadOnly: true}, store.Doc{Kind: "workspace", ID: c.WorkspaceID, Workspace: c.WorkspaceID, Expected: &wr, ReadOnly: true})...), err
}
