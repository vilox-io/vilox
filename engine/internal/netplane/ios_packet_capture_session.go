package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func (s *IOSPacketCaptureService) guards(ctx context.Context, r iosPacketCaptureRecord, stopping bool) ([]store.Doc, error) {
	var session Session
	sr, err := s.n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Owner.NetworkSessionID, r.WorkspaceID, &session)
	if err != nil {
		return nil, err
	}
	if session.SessionID != r.Plan.Owner.NetworkSessionID || session.DeviceID != r.Device.DeviceID || sessionPrincipal(session) != r.PrincipalID {
		return nil, errors.New("IOS_PACKET_CAPTURE_SESSION_OWNER_CHANGED")
	}
	docs := []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &sr}}
	sourceGuards, err := s.n.captureNativeOwnerGuards(ctx, r.WorkspaceID, r.Device, r.Plan.Owner)
	if err != nil {
		return nil, err
	}
	docs = append(docs, sourceGuards...)
	var owner iosPacketCaptureOwner
	or, err := s.n.DB.Get(ctx, "ios_packet_capture_owner", r.Device.DeviceID, &owner)
	if err != nil || owner.DeviceID != r.Device.DeviceID || owner.CaptureID != r.Plan.Owner.CaptureID || owner.WorkspaceID != r.WorkspaceID {
		return nil, errors.New("IOS_PACKET_CAPTURE_DEVICE_OWNER_CHANGED")
	}
	var resource contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(ctx, "closure", iosPacketCaptureResource(r).ResourceID, r.WorkspaceID, &resource)
	want := iosPacketCaptureResource(r)
	if err != nil || resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata) || resource.Status == "closed" {
		return nil, errors.New("IOS_PACKET_CAPTURE_CLOSURE_OWNER_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "ios_packet_capture_owner", ID: r.Device.DeviceID, ReadOnly: true, Expected: &or}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &cr})
	if stopping {
		return docs, nil
	}
	effective, err := iosPacketEffectiveCapture(session, r.ManualReturn)
	if err != nil {
		return nil, err
	}
	if r.ManualReturn {
		guard, guardErr := s.n.iosPacketManualPrincipalGuard(ctx, session)
		if guardErr != nil {
			return nil, guardErr
		}
		docs = append(docs, guard)
	}
	if !iosAgentScopeMatches(r.Device, effective.Scope) {
		return nil, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	carrier, err := s.n.captureControlDevice(ctx, r.Device)
	if err != nil {
		return nil, err
	}
	docs = append(docs, iosAgentControlGuard(carrier))
	var packetCarrier contracts.NetworkCaptureCarrier
	carrierRevision, err := s.n.DB.GetInWorkspace(ctx, "network_capture_carrier", r.CarrierID, r.WorkspaceID, &packetCarrier)
	if err != nil {
		return nil, err
	}
	if r.Plan.IOSPacketTunnelPlan == nil || packetCarrier.CarrierID != r.CarrierID || packetCarrier.Owner != r.Plan.Owner || packetCarrier.BindingID != r.BindingID || packetCarrier.AttemptID != r.AttemptID || packetCarrier.WorkspaceID != r.WorkspaceID || packetCarrier.TransportKind != "ios-packet-tunnel" || packetCarrier.EngineIdentity != s.config.EngineInstance || packetCarrier.DeviceAddress != r.Plan.IOSPacketTunnelPlan.CarrierAddress || packetCarrier.IosPacketTunnelTLS == nil || captureHash(*packetCarrier.IosPacketTunnelTLS) != captureHash(r.Plan.IOSPacketTunnelPlan.CarrierTLS) || packetCarrier.State == "closed" {
		return nil, errors.New("IOS_PACKET_CAPTURE_OWNED_ENDPOINT_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "network_capture_carrier", ID: r.CarrierID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &carrierRevision})

	var preparation contracts.PreparationRecord
	if _, err = s.n.DB.GetInWorkspace(ctx, "preparation", carrier.IosAgentControl.ControlPreparationID, r.WorkspaceID, &preparation); err != nil {
		return nil, err
	}
	source, _, err := s.n.captureNativeSource(ctx, r.WorkspaceID, carrier)
	if err != nil {
		return nil, err
	}
	provider, ok := s.config.Adapter.(providers.NetworkCaptureSourceProvider)
	if !ok {
		return nil, errors.New("IOS_PACKET_CAPTURE_SOURCE_IDENTITY_UNAVAILABLE")
	}
	identity, err := provider.VerifyNetworkCaptureSource(ctx, carrier, preparation, source)
	if err != nil {
		return nil, err
	}
	if r.Plan.IOSPacketTunnelPlan == nil || identity.IOSPacketTunnel == nil || captureHash(*identity.IOSPacketTunnel) != captureHash(r.Plan.IOSPacketTunnelPlan.SourceIdentity) {
		return nil, errors.New("IOS_PACKET_CAPTURE_SOURCE_IDENTITY_CHANGED")
	}

	var route contracts.ProxyRoute
	rr, err := s.n.DB.GetInWorkspace(ctx, "proxy_route", r.Route.RouteID, r.WorkspaceID, &route)
	if err != nil || route.State != "ready" || route.ProofRef == "" || captureHash(route) != captureHash(r.Route) {
		return nil, errors.New("IOS_PACKET_CAPTURE_ROUTE_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "proxy_route", ID: route.RouteID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &rr})
	var binding contracts.Binding
	bindingID := r.BindingID
	if r.runScoped() {
		if session.Owner.Kind != "run" || session.Owner.RunID != r.RunID || session.Capture.GrantedRunID != r.RunID ||
			session.Capture.Facts.NativeCaptureID != r.Plan.Owner.CaptureID || session.RouteID != r.Route.RouteID ||
			session.Capture.Scope.Authority.DefinitionHash != session.Owner.DefinitionHash {
			return nil, errors.New("IOS_PACKET_CAPTURE_RUN_OWNER_CHANGED")
		}
		var run contracts.Run
		if _, err = s.n.DB.GetInWorkspace(ctx, "run", r.RunID, r.WorkspaceID, &run); err != nil {
			return nil, err
		}
		if run.Lifecycle != "running" || run.SealedAt != "" || run.CancelRequested ||
			slices.Contains(run.CancelledDeviceIDs, r.Device.DeviceID) || !slices.Contains(run.DeviceIDs, r.Device.DeviceID) ||
			run.DefinitionHash != session.Owner.DefinitionHash || run.NetworkSessions[r.Device.DeviceID] != session.SessionID {
			return nil, errors.New("ATTEMPT_CANCELLED")
		}
		return append(docs, runAttemptAdmissionGuard(run, r.Device.DeviceID, session.SessionID)), nil
	}
	if r.AttemptID == "" {
		bindingID = session.BindingID
	}
	br, err := s.n.DB.GetInWorkspace(ctx, "binding", bindingID, r.WorkspaceID, &binding)
	if err != nil || binding.SessionID != session.SessionID || binding.DeviceID != r.Device.DeviceID || binding.BindingID != bindingID || binding.State != "active" || !binding.Ready {
		return nil, errors.New("IOS_PACKET_CAPTURE_BINDING_CHANGED")
	}
	if bindingID != r.BindingID {
		var link store.NetworkBindingSource
		id := store.NetworkBindingSourceID(r.WorkspaceID, bindingID, captureRootSourceID(r.Plan.Owner.CaptureID, r.Plan.Owner.Generation))
		lr, e := s.n.DB.GetInWorkspace(ctx, "network_binding_source", id, r.WorkspaceID, &link)
		if e != nil || link.SourceBindingID != r.BindingID || link.CaptureID != r.Plan.Owner.CaptureID || link.SourceGeneration != r.Plan.Owner.Generation || link.State != "active" || link.RulesGeneration != binding.Revision {
			return nil, errors.Join(e, errors.New("NETWORK_SOURCE_ASSOCIATION_CHANGED"))
		}
		docs = append(docs, store.Doc{Kind: "network_binding_source", ID: id, Workspace: r.WorkspaceID, Expected: &lr, ReadOnly: true})
	}
	docs = append(docs, store.Doc{Kind: "binding", ID: binding.BindingID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &br})
	if r.AttemptID == "" {
		if session.Owner.Kind != "manual" || session.State != "active" || binding.OwnerScope != "manual" || binding.OwnerID != session.SessionID {
			return nil, errors.New("IOS_PACKET_CAPTURE_SESSION_OWNER_CHANGED")
		}
		return docs, nil
	}
	if session.Owner.Kind != "run" || session.Owner.RunID != r.RunID || session.Capture.GrantedRunID != r.RunID || session.Capture.Grant.ScopeHash != session.Capture.ScopeHash || binding.OwnerScope != "run" || binding.OwnerID != r.RunID || binding.AttemptID != r.AttemptID || binding.EndpointID != r.EndpointID {
		return nil, errors.New("IOS_PACKET_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	var endpoint contracts.NetworkAttemptEndpoint
	er, err := s.n.DB.GetInWorkspace(ctx, "network_endpoint", r.EndpointID, r.WorkspaceID, &endpoint)
	if err != nil || endpoint.State != "active" || endpoint.BindingID != r.BindingID || endpoint.SessionID != session.SessionID || endpoint.DeviceID != r.Device.DeviceID || endpoint.RunID != r.RunID || endpoint.AttemptID != r.AttemptID || endpoint.RouteID != r.Plan.Owner.RouteID || endpoint.HostAddress != r.HostProxyAddress || endpoint.DefinitionHash != session.Owner.DefinitionHash {
		return nil, errors.New("IOS_PACKET_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "network_endpoint", ID: endpoint.EndpointID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &er})
	var attempt contracts.Attempt
	ar, err := s.n.DB.GetInWorkspace(ctx, "attempt", r.AttemptID, r.WorkspaceID, &attempt)
	if err != nil || attempt.RunID != r.RunID || attempt.DeviceID != r.Device.DeviceID || attempt.DefinitionHash != session.Owner.DefinitionHash || attempt.Lifecycle != "running" || attempt.SealedAt != "" {
		return nil, errors.New("IOS_PACKET_CAPTURE_ATTEMPT_SEALED")
	}
	var run contracts.Run
	_, err = s.n.DB.GetInWorkspace(ctx, "run", r.RunID, r.WorkspaceID, &run)
	if err != nil || run.WorkspaceID != r.WorkspaceID || run.DefinitionHash != session.Owner.DefinitionHash || run.Lifecycle != "running" || run.SealedAt != "" || run.CancelRequested || slices.Contains(run.CancelledDeviceIDs, r.Device.DeviceID) || !slices.Contains(run.DeviceIDs, r.Device.DeviceID) {
		return nil, errors.New("ATTEMPT_CANCELLED")
	}
	docs = append(docs, store.Doc{Kind: "attempt", ID: attempt.AttemptID, Workspace: r.WorkspaceID, ReadOnly: true, Expected: &ar}, runAttemptAdmissionGuard(run, r.Device.DeviceID, r.Plan.Owner.NetworkSessionID))
	return docs, nil
}

// The caller holds Netplane.mu and consumes these guards in the same source or
// request admission transaction. A public socket and self-reported headers can
// never stand in for this authenticated packet producer.
func (n *Netplane) iosPacketRequestAdmissionLocked(ctx context.Context, l *listener, source captureIngressSource) ([]store.Doc, error) {
	if n.IOSPacketCapture == nil || !isIOSPacketCapture(l.session) || !source.GatewayTCP || source.Owner.CaptureID == "" || source.Owner.CaptureID != l.session.Capture.Facts.NativeCaptureID || source.Owner.NetworkSessionID != l.session.SessionID || source.Owner.DeviceID != l.session.DeviceID {
		return nil, errors.New("IOS_PACKET_CAPTURE_AUTHENTICATED_SOURCE_REQUIRED")
	}
	r, _, err := n.IOSPacketCapture.record(ctx, l.workspaceID, source.Owner.CaptureID)
	if err != nil {
		return nil, err
	}
	if r.Closed || r.Closing || r.StopRequestID != "" || r.LastKind != "start" || r.LastRequestID == "" || r.ErrorCode != "" || r.EngineInstance != n.IOSPacketCapture.config.EngineInstance || r.Plan.Owner != source.Owner || r.Plan.PlanHash != source.PlanHash || r.CarrierID != source.CarrierID || source.Manual != (r.RunID == "") || r.Plan.IOSPacketTunnelPlan == nil || r.Derivation == nil {
		return nil, errors.New("IOS_PACKET_CAPTURE_SOURCE_NOT_ADMITTED")
	}
	var session Session
	sessionRevision, err := n.DB.GetInWorkspace(ctx, "network_session", l.session.SessionID, l.workspaceID, &session)
	if err != nil || !sameSession(session, l.session) {
		return nil, errors.New("IOS_PACKET_CAPTURE_SESSION_CHANGED")
	}
	c, err := iosPacketEffectiveCapture(session, r.ManualReturn)
	if err != nil {
		return nil, err
	}
	if c.ScopeHash == "" || captureHash(c.Scope) != c.ScopeHash || c.Grant.ScopeHash != c.ScopeHash || captureHash(c.Grant.Scope) != c.ScopeHash || c.Grant.ApprovedBy != r.PrincipalID || sessionPrincipal(session) != r.PrincipalID || !slices.Contains(c.Scope.ResourceKeys, iosPacketSourceKey(r.Plan.IOSPacketTunnelPlan.SourceIdentity)) || !slices.Contains(c.Scope.ResourceKeys, iosPacketPolicyKey(r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash)) || r.Derivation.ApprovedScopeHash != c.ScopeHash || r.Derivation.ApprovedGrantHash != captureHash(c.Grant) || r.Derivation.SessionScopeHash != session.Capture.ScopeHash || r.Derivation.SessionApprovalHash != captureHash(session.Capture.Grant) || r.Derivation.NativePlanHash != r.Plan.PlanHash || r.Derivation.PolicyHash != r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash || r.Derivation.SourceIdentityHash != captureHash(r.Plan.IOSPacketTunnelPlan.SourceIdentity) {
		return nil, errors.New("IOS_PACKET_CAPTURE_SOURCE_GRANT_CHANGED")
	}
	var carrier contracts.NetworkCaptureCarrier
	carrierRevision, err := n.DB.GetInWorkspace(ctx, "network_capture_carrier", r.CarrierID, r.WorkspaceID, &carrier)
	if err != nil {
		return nil, err
	}
	live := n.carriers[r.CarrierID]
	if live == nil || live.closing || live.host == nil || carrier.Owner != source.Owner || carrier.CarrierID != source.CarrierID || carrier.TransportKind != "ios-packet-tunnel" || carrier.EngineIdentity != r.EngineInstance || carrier.DeviceAddress != r.Plan.CarrierAddress || carrier.BindingID != r.BindingID || carrier.AttemptID != r.AttemptID || carrier.State == "closed" || captureHash(carrier) != captureHash(live.info) {
		return nil, errors.New("IOS_PACKET_CAPTURE_HOST_SOURCE_CHANGED")
	}
	facts := live.host.Snapshot()
	if !facts.Authenticated || !facts.TunnelStarted || facts.SocketClosed || facts.TunnelRetired || facts.ProducersRetired {
		return nil, errors.New("IOS_PACKET_CAPTURE_HOST_NOT_AUTHENTICATED")
	}
	// Status sampling updates journal cursors and timestamps concurrently
	// with packet ingress. Validate the capture itself in the admission
	// transaction so an observation of the same live source cannot drop TCP.
	expectedCapture := iosPacketAdmissionFacts(r)
	captureGuard := store.Doc{Kind: "ios_packet_capture", ID: r.Plan.Owner.CaptureID, Workspace: r.WorkspaceID, ReadOnly: true,
		Check: func(raw json.RawMessage) error {
			var current iosPacketCaptureRecord
			if err := contracts.DecodeJSON(raw, &current); err != nil {
				return err
			}
			if !reflect.DeepEqual(iosPacketAdmissionFacts(current), expectedCapture) {
				return errors.New("IOS_PACKET_CAPTURE_SOURCE_CHANGED_DURING_ADMISSION")
			}
			return nil
		}}
	docs := []store.Doc{
		{Kind: "network_session", ID: session.SessionID, Workspace: r.WorkspaceID, Expected: &sessionRevision, ReadOnly: true},
		captureGuard,
		{Kind: "network_capture_carrier", ID: r.CarrierID, Workspace: r.WorkspaceID, Expected: &carrierRevision, ReadOnly: true},
	}
	if r.runScoped() {
		if l.current == nil || session.Owner.Kind != "run" || session.Owner.RunID != r.RunID || session.Capture.GrantedRunID != r.RunID {
			return nil, errors.New("IOS_PACKET_CAPTURE_RUN_OWNER_CHANGED")
		}
		window, revision, err := n.iosPacketWindow(ctx, l.current.Info)
		if err != nil || window.CaptureID != r.Plan.Owner.CaptureID || window.State != "open" {
			return nil, errors.Join(err, errors.New("IOS_PACKET_CAPTURE_WINDOW_NOT_OPEN"))
		}
		docs = append(docs, store.Doc{Kind: "ios_packet_window", ID: window.AttemptID, Workspace: r.WorkspaceID, Expected: &revision, ReadOnly: true})
	}
	if r.ManualReturn {
		guard, guardErr := n.iosPacketManualPrincipalGuard(ctx, session)
		if guardErr != nil {
			return nil, guardErr
		}
		docs = append(docs, guard)
	}
	return docs, nil
}

func iosPacketAdmissionFacts(r iosPacketCaptureRecord) iosPacketCaptureRecord {
	r.EventAfter, r.EventHigh, r.Result.EventHighWatermark = "", "", ""
	if r.Result.IosPacketTunnel != nil {
		facts := *r.Result.IosPacketTunnel
		facts.OSStatusObservedAt, facts.JournalObservedAt, facts.ConfigurationObservedAt = "", "", ""
		facts.ConfigurationLease.ObservedAt = ""
		r.Result.IosPacketTunnel = &facts
	}
	return r
}
