package netplane

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpncarrier"
)

type IOSPacketCaptureConfig struct {
	EnsureControl  func(context.Context, string, string, string) (contracts.Device, error)
	CloseControl   func(context.Context, string, string) error
	Adapter        providers.NetworkCaptureAdapter
	EngineInstance string
}
type IOSPacketCaptureService struct {
	n          *Netplane
	config     IOSPacketCaptureConfig
	locks      sync.Map
	identities sync.Map
}

// Private journal: the carrier token is never copied to a public Session,
// evidence or event. Public facts contain only exact native and route locators.
type iosPacketCaptureRecord struct {
	SourceRetirement     *iosPacketSourceRetirement                   `json:"sourceRetirement,omitempty"`
	Derivation           *iosPacketPlanDerivation                     `json:"derivation,omitempty"`
	ObservationRequestID string                                       `json:"observationRequestId"`
	ObservationPending   bool                                         `json:"observationPending"`
	ObservationResult    *contracts.NativeNetworkCaptureRoutingResult `json:"observationResult,omitempty"`
	RootAdmitted         bool                                         `json:"rootAdmitted"`
	ManualReturn         bool                                         `json:"manualReturn"`
	WorkspaceID          string                                       `json:"workspaceId"`
	BindingID            string                                       `json:"bindingId"`
	EndpointID           string                                       `json:"endpointId,omitempty"`
	RunID                string                                       `json:"runId,omitempty"`
	AttemptID            string                                       `json:"attemptId,omitempty"`
	PrincipalID          string                                       `json:"principalId"`
	EngineInstance       string                                       `json:"engineInstance"`
	CarrierID            string                                       `json:"carrierId,omitempty"`
	HostProxyAddress     string                                       `json:"hostProxyAddress"`
	Device               contracts.Device                             `json:"device"`
	Route                contracts.ProxyRoute                         `json:"route"`
	Plan                 providers.NetworkCapturePlan                 `json:"plan"`
	Result               contracts.NativeNetworkCaptureResult         `json:"result"`
	LastRequestID        string                                       `json:"lastRequestId,omitempty"`
	LastKind             string                                       `json:"lastKind,omitempty"`
	Pending              bool                                         `json:"pending"`
	StopRequestID        string                                       `json:"stopRequestId,omitempty"`
	StopTimeoutMs        int64                                        `json:"stopTimeoutMs"`
	EventAfter           string                                       `json:"eventAfter"`
	EventHigh            string                                       `json:"eventHigh"`
	Closed               bool                                         `json:"closed"`
	Closing              bool                                         `json:"closing"`
	ProofRef             string                                       `json:"proofRef,omitempty"`
	ErrorCode            string                                       `json:"errorCode,omitempty"`
}
type iosPacketCaptureOwner struct {
	DeviceID    string `json:"deviceId"`
	WorkspaceID string `json:"workspaceId"`
	CaptureID   string `json:"captureId"`
}

func (n *Netplane) ConfigureIOSPacketCapture(c IOSPacketCaptureConfig) error {
	if c.Adapter == nil || c.EngineInstance == "" {
		return errors.New("IOS_PACKET_CAPTURE_CONFIGURATION_REQUIRED")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.IOSPacketCapture != nil {
		return errors.New("IOS_PACKET_CAPTURE_ALREADY_CONFIGURED")
	}
	n.IOSPacketCapture = &IOSPacketCaptureService{n: n, config: c}
	return nil
}
func (s *IOSPacketCaptureService) lock(id string) func() {
	v, _ := s.locks.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}
func (s *IOSPacketCaptureService) record(ctx context.Context, workspace, id string) (r iosPacketCaptureRecord, revision int64, err error) {
	revision, err = s.n.DB.GetInWorkspace(ctx, "ios_packet_capture", id, workspace, &r)
	if err == nil && (r.WorkspaceID != workspace || r.Plan.Platform != "ios" || r.Plan.Owner.CaptureID != id || r.Plan.Owner.DeviceID != r.Device.DeviceID || contracts.Validate("NativeNetworkCaptureOwner", r.Plan.Owner) != nil || r.Plan.Owner.RouteID != r.Route.RouteID || r.Route.SessionID != r.Plan.Owner.NetworkSessionID || r.Route.DeviceID != r.Device.DeviceID || r.EngineInstance == "") {
		err = errors.New("IOS_PACKET_CAPTURE_STORED_OWNER_MISMATCH")
	}
	return
}
func iosPacketCaptureResource(r iosPacketCaptureRecord) contracts.ResourceClosure {
	resource := contracts.ResourceClosure{ResourceID: r.Plan.Owner.CaptureID + ":vpn", Kind: "ios_packet_vpn_capture", OwnerScope: "network_session", OwnerID: r.Plan.Owner.NetworkSessionID, DeviceID: r.Device.DeviceID, Critical: true, Status: "pending", Metadata: map[string]any{"captureId": r.Plan.Owner.CaptureID, "sessionId": r.Plan.Owner.NetworkSessionID, "bindingId": r.BindingID, "routeId": r.Plan.Owner.RouteID, "generation": r.Plan.Owner.Generation, "engineInstance": r.EngineInstance}}
	if r.AttemptID != "" {
		resource.OwnerScope, resource.OwnerID, resource.RequiredForVerdict = "attempt", r.AttemptID, true
	} else if r.runScoped() {
		resource.OwnerScope, resource.OwnerID, resource.RequiredForVerdict = "run", r.RunID, true
	}
	return resource
}
func iosPacketCaptureEvent(r iosPacketCaptureRecord) map[string]any {
	data := map[string]any{"captureSourceId": r.Plan.Owner.CaptureID, "captureId": r.Plan.Owner.CaptureID, "sessionId": r.Plan.Owner.NetworkSessionID, "bindingId": r.BindingID, "deviceId": r.Device.DeviceID, "generation": r.Plan.Owner.Generation, "carrierId": r.CarrierID}
	if r.Plan.IOSPacketTunnelPlan != nil {
		data["nativePlanHash"] = r.Plan.PlanHash
		data["authorizationPolicyHash"] = r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash
	}
	if r.Derivation != nil {
		data["planDerivation"] = r.Derivation
	}
	return data
}

func (s *IOSPacketCaptureService) routingOwner(ctx context.Context, r iosPacketCaptureRecord, queryOnly bool) (contracts.NativeNetworkCaptureRoutingResult, error) {
	var result contracts.NativeNetworkCaptureRoutingResult
	adapter, ok := s.config.Adapter.(providers.NetworkCaptureRoutingAdapter)
	if !ok {
		return result, errors.New("IOS_PACKET_CAPTURE_ROUTING_UNAVAILABLE")
	}
	source, _, err := s.n.captureNativeSource(ctx, r.WorkspaceID, r.Device)
	if err != nil {
		return result, err
	}
	identities, ok := s.config.Adapter.(providers.NetworkCaptureSourceProvider)
	if !ok {
		return result, errors.New("IOS_PACKET_CAPTURE_SOURCE_IDENTITY_UNAVAILABLE")
	}
	identity, err := identities.NetworkCaptureSourceIdentity(source)
	if err != nil {
		return result, err
	}
	if identity.IOSPacketTunnel == nil {
		return result, errors.New("IOS_PACKET_CAPTURE_SOURCE_IDENTITY_UNAVAILABLE")
	}
	owner := r.Plan.Owner
	request := contracts.NativeNetworkCaptureRoutingRequest{ProtocolVersion: contracts.NativeProtocolVersion, Platform: "ios", DeviceID: r.Device.DeviceID, PreparationID: owner.PreparationID, ObservationKind: "vpn-configuration", Owner: &owner, RequestID: r.ObservationRequestID, QueryOnly: &queryOnly, IosPacketTunnelDeliveryIdentity: identity.IOSPacketTunnel.Delivery}
	result, err = adapter.NetworkCaptureRouting(ctx, r.Device, request)
	if err != nil {
		slog.WarnContext(ctx, "iOS packet routing observation failed", "deviceId", r.Device.DeviceID, "preparationId", owner.PreparationID,
			"captureId", owner.CaptureID, "nativeRequestId", r.ObservationRequestID, "queryOnly", queryOnly, "causes", providers.FailureCauses(err))
		return result, err
	}
	if contracts.Validate("NativeNetworkCaptureRoutingResult", result) != nil || result.ObservationKind != "vpn-configuration" || result.Owner == nil || *result.Owner != owner || result.RequestID != r.ObservationRequestID || result.Platform != "ios" || result.DeviceID != owner.DeviceID || result.PreparationID != owner.PreparationID {
		return result, errors.New("IOS_PACKET_CAPTURE_ROUTING_RECEIPT_MISMATCH")
	}
	return result, nil
}

func (s *IOSPacketCaptureService) settleObservation(ctx context.Context, r iosPacketCaptureRecord) (iosPacketCaptureRecord, error) {
	if !r.ObservationPending {
		return r, nil
	}
	result, err := s.routingOwner(ctx, r, true)
	if err != nil {
		return r, err
	}
	r.ObservationResult = &result
	r.ObservationPending = !iosPacketForegroundQuiescent(r)
	if err = s.save(ctx, r, "network.ios_packet_capture_routing_observed", nil); err != nil {
		return r, err
	}
	if r.ObservationPending {
		return r, errors.New("IOS_PACKET_CAPTURE_ROUTING_UNSETTLED")
	}
	return r, nil
}

func iosPacketForegroundQuiescent(r iosPacketCaptureRecord) bool {
	if r.ObservationResult == nil || r.ObservationResult.IosForegroundHandoff == nil {
		return false
	}
	facts := r.ObservationResult.IosForegroundHandoff
	return facts.RequestID == r.ObservationRequestID && facts.ControlQuiescent != nil && *facts.ControlQuiescent
}

// Prepare records the sole device owner before reserving a route or admitting
// Native Prepare. A crash at any boundary retains a concrete cleanup journal.
func (s *IOSPacketCaptureService) Prepare(ctx context.Context, session Session, b contracts.Binding) (r iosPacketCaptureRecord, err error) {
	return s.prepare(ctx, session, b, false, false)
}

func (r iosPacketCaptureRecord) runScoped() bool {
	return r.RunID != "" && r.AttemptID == ""
}

func (s *IOSPacketCaptureService) prepare(ctx context.Context, session Session, b contracts.Binding, manualReturn, runScoped bool) (r iosPacketCaptureRecord, err error) {
	if s.n.Routes == nil {
		return r, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	effective, err := iosPacketEffectiveCapture(session, manualReturn)
	if err != nil {
		return r, err
	}
	var d contracts.Device
	if _, err = s.n.DB.Get(ctx, "device", session.DeviceID, &d); err != nil {
		return r, err
	}
	if d.Platform != "ios" || d.Kind != "physical" || !capturePresenceAllowsControlProof(d) || !iosAgentScopeMatches(d, effective.Scope) {
		return r, errors.New("IOS_PACKET_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	if effective.Scope.Requested.Kind != "connection" {
		return r, errors.New("IOS_PACKET_CAPTURE_CONNECTION_SCOPE_REQUIRED")
	}
	routeID := session.RouteID
	if b.AttemptID != "" && !runScoped {
		var endpoint contracts.NetworkAttemptEndpoint
		if _, err = s.n.DB.GetInWorkspace(ctx, "network_endpoint", b.EndpointID, session.WorkspaceID, &endpoint); err != nil {
			return r, err
		}
		if endpoint.BindingID != b.BindingID || endpoint.RunID != session.Owner.RunID || endpoint.AttemptID != b.AttemptID || endpoint.State != "active" {
			return r, errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
		}
		routeID = endpoint.RouteID
	}
	route, err := s.n.Routes.GetReady(ctx, session.WorkspaceID, routeID, d.DeviceID)
	if err != nil {
		return r, err
	}
	if route.Kind != "direct" {
		return r, errors.New("IOS_PACKET_CAPTURE_DIRECT_ROUTE_REQUIRED")
	}
	source, sourceGuards, err := s.n.captureNativeSource(ctx, session.WorkspaceID, d)
	if err != nil {
		return r, err
	}
	if source.State != "completed" {
		return r, errors.New("IOS_PACKET_CAPTURE_CONFIGURED_SOURCE_NOT_READY")
	}
	if manualReturn {
		principalGuard, guardErr := s.n.iosPacketManualPrincipalGuard(ctx, session)
		if guardErr != nil {
			return r, guardErr
		}
		previousGuards, guardErr := s.n.iosPacketManualPreviousSourceGuards(ctx, session)
		if guardErr != nil {
			return r, guardErr
		}
		sourceGuards = append(sourceGuards, principalGuard)
		sourceGuards = append(sourceGuards, previousGuards...)
	}
	token, err := vpncarrier.NewToken()
	if err != nil {
		return r, err
	}
	id := store.ID("ios_packet_capture")
	owner := contracts.NativeNetworkCaptureOwner{DeviceID: d.DeviceID, PreparationID: source.PreparationID, NetworkSessionID: session.SessionID, RouteID: route.RouteID, CaptureID: id, Generation: store.ID("capture_generation")}
	// The host proxy belongs to the route. PacketTunnel uses the separately
	// frozen TLS packet carrier, not the other platforms' native proxy field.
	r = iosPacketCaptureRecord{ManualReturn: manualReturn, WorkspaceID: session.WorkspaceID, BindingID: b.BindingID, EndpointID: b.EndpointID, AttemptID: b.AttemptID, PrincipalID: sessionPrincipal(session), EngineInstance: s.config.EngineInstance, Device: d, Route: route, HostProxyAddress: route.HostAddress, Plan: providers.NetworkCapturePlan{Platform: "ios", Owner: owner, CarrierToken: token}, EventAfter: "0", EventHigh: "0"}
	if b.OwnerScope == "run" {
		r.RunID = b.OwnerID
	}
	if runScoped {
		r.AttemptID, r.EndpointID = "", ""
	}
	// This owner and original observation request exist durably before the
	// routing bridge activates Agent to read current manager state.
	r.ObservationRequestID = store.ID("capture_routing")
	r.ObservationPending = true
	s.n.mu.Lock()
	var current Session
	sr, err := s.n.DB.GetInWorkspace(ctx, "network_session", session.SessionID, session.WorkspaceID, &current)
	if err == nil && !sameSession(current, session) {
		err = store.ErrConflict
	}
	var configurationLease iosPacketConfigurationLease
	leaseRevision, leaseErr := s.n.DB.GetInWorkspace(ctx, "ios_packet_configuration_lease", session.SessionID, session.WorkspaceID, &configurationLease)
	var leaseGuard []store.Doc
	if leaseErr == nil {
		if configurationLease.Closed || configurationLease.RestoreRequestID != "" {
			err = errors.New("IOS_PACKET_CONFIGURATION_LEASE_FINALIZING")
		} else {
			leaseGuard = append(leaseGuard, store.Doc{Kind: "ios_packet_configuration_lease", ID: session.SessionID, Workspace: session.WorkspaceID, Expected: &leaseRevision, ReadOnly: true})
		}
	} else if !errors.Is(leaseErr, store.ErrNotFound) {
		err = leaseErr
	}
	var old iosPacketCaptureOwner
	or, oe := s.n.DB.Get(ctx, "ios_packet_capture_owner", d.DeviceID, &old)
	od := store.Doc{Kind: "ios_packet_capture_owner", ID: d.DeviceID, Value: iosPacketCaptureOwner{DeviceID: d.DeviceID, WorkspaceID: r.WorkspaceID, CaptureID: id}}
	if errors.Is(oe, store.ErrNotFound) {
		od.CreateOnly = true
	} else if oe != nil {
		err = oe
	} else if old.CaptureID != "" || old.WorkspaceID != "" {
		err = errors.New("IOS_PACKET_CAPTURE_DEVICE_BUSY")
	} else {
		od.Expected = &or
	}
	if err == nil {
		c, selectionErr := iosPacketEffectiveCapture(current, manualReturn)
		if selectionErr != nil {
			s.n.mu.Unlock()
			return r, selectionErr
		}
		approvalState := c.State
		projectIOSPacketCapture(&c, r)
		if b.OwnerScope == "run" && c.Scope.Authority.Kind == "definition" {
			c.State = approvalState
		}
		c.UpdatedAt = store.Now()
		setIOSPacketEffectiveCapture(&current, c, manualReturn)
		docs := []store.Doc{iosAgentControlGuard(d), od, {Kind: "network_session", ID: session.SessionID, Workspace: r.WorkspaceID, Expected: &sr, Value: current}, {Kind: "ios_packet_capture", ID: id, Workspace: r.WorkspaceID, CreateOnly: true, Value: r}, {Kind: "closure", ID: iosPacketCaptureResource(r).ResourceID, Workspace: r.WorkspaceID, CreateOnly: true, Value: iosPacketCaptureResource(r)}}
		docs = append(docs, sourceGuards...)
		docs = append(docs, leaseGuard...)
		if r.AttemptID != "" {
			docs = append(docs, store.Doc{Kind: "ios_packet_attempt_capture", ID: r.AttemptID, Workspace: r.WorkspaceID, CreateOnly: true, Value: map[string]string{"captureId": id, "bindingId": b.BindingID, "runId": r.RunID}})
		}
		err = s.n.DB.Batch(ctx, docs, "network.ios_packet_capture_routing_intent", b.BindingID, iosPacketCaptureEvent(r))
		if err == nil {
			session = current
			if listener := s.n.listeners[session.SessionID]; listener != nil {
				listener.session = current
			}
		}
	}
	s.n.mu.Unlock()
	if err != nil {
		return r, err
	}
	unlock := s.lock(id)
	defer func() { unlock() }()
	// The adapter supplies authenticated delivery identity from the actual
	// installed preparation; the native read adds configuration/AppGroup epoch.
	routing, err := s.routingOwner(ctx, r, false)
	if err != nil {
		r.ErrorCode = err.Error()
		return r, errors.Join(err, s.save(ctx, r, "network.ios_packet_capture_routing_failed", nil))
	}
	r.ObservationResult = &routing
	r.ObservationPending = !iosPacketForegroundQuiescent(r)
	if err = s.save(ctx, r, "network.ios_packet_capture_routing_observed", nil); err != nil {
		return r, err
	}
	facts := routing.IosPacketTunnel
	if facts == nil || !facts.Supported || facts.ConfigurationBaselineHash == "" || facts.PersistentConfigurationHash == "" || facts.OSStatusObservedAt == "" {
		return r, errors.New("IOS_PACKET_CAPTURE_ROUTING_UNAVAILABLE")
	}
	if r.ObservationPending {
		return r, errors.New("IOS_PACKET_CAPTURE_ROUTING_UNSETTLED")
	}
	if !((facts.ConfigurationPresence == "absent" && facts.SystemVPNStatus == "invalid" && facts.ConfigurationBaselineHash == iosAbsentConfigurationHash) ||
		(facts.ConfigurationPresence == "present" && facts.SystemVPNStatus == "disconnected" && (facts.ConfigurationBaselineHash == facts.PersistentConfigurationHash ||
			leaseErr == nil && facts.ConfigurationBaselineHash == configurationLease.BaselineHash && facts.PersistentConfigurationHash == configurationLease.PersistentConfigurationHash))) {
		return r, errors.New("IOS_PACKET_CAPTURE_EXISTING_VPN_CONFLICT")
	}
	dns, err := readIOSPacketDNSPolicy(ctx)
	if err != nil {
		return r, err
	}
	security, tlsFacts, err := s.sessionTLS(session.SessionID)
	if err != nil {
		return r, err
	}
	tokenHash := sha256.Sum256([]byte(token))
	s.n.mu.Lock()
	listener := s.n.listeners[session.SessionID]
	if !listenerLive(listener) || listener.CA == nil || listener.CA.Cert == nil {
		s.n.mu.Unlock()
		return r, errors.New("IOS_PACKET_CAPTURE_CA_UNAVAILABLE")
	}
	caHash := sha256.Sum256(listener.CA.Cert.Raw)
	s.n.mu.Unlock()
	plan := contracts.IOSPacketTunnelPlan{ConfigurationLeaseID: owner.NetworkSessionID, CaptureCASHA256: hex.EncodeToString(caHash[:]), SourceIdentity: facts.SourceIdentity, ConfigurationBaselineHash: facts.ConfigurationBaselineHash, PersistentConfigurationHash: facts.PersistentConfigurationHash, CaptureScope: contracts.IOSPacketTunnelCaptureScope{Kind: "connection"}, RoutingMethod: "destination-ip", EngineIdentity: s.config.EngineInstance, CarrierTLS: tlsFacts, CarrierTokenSHA256: hex.EncodeToString(tokenHash[:]), Ipv4: contracts.IOSPacketTunnelIPv4{Address: "192.0.2.1", SubnetMask: "255.255.255.255"}, Ipv6: contracts.IOSPacketTunnelIPv6{Address: "2001:db8::1", PrefixLength: 128}, DnsServers: []string{"192.0.2.2", "2001:db8::2"}, DnsPolicy: dns, Mtu: 1280, IncludeAllNetworks: true, ExcludeDeviceCommunication: true, MandatoryPlatformExceptions: []string{"platform-maintenance", "captive-portal", "carrier-services", "companion-device", "device-communication"}}
	plan.ExcludeAPNs = effective.Scope.Authority.Kind == "definition"
	r.ObservationPending = false
	r.ObservationResult = &routing
	r.Plan.IOSPacketTunnelPlan = &plan
	if err = s.save(ctx, r, "network.ios_packet_capture_routing_observed", nil); err != nil {
		return r, err
	}
	carrier, err := s.n.reservePacketCaptureCarrier(ctx, session, b, d, route, owner, &packetCaptureListenerSecurity{TLS: security, Facts: tlsFacts, EngineIdentity: s.config.EngineInstance, RunScoped: runScoped}, func(carrier contracts.NetworkCaptureCarrier) ([]store.Doc, error) {
		current, revision, loadErr := s.record(ctx, r.WorkspaceID, id)
		if loadErr != nil {
			return nil, loadErr
		}
		if current.CarrierID != "" || current.Plan.Owner != owner {
			return nil, errors.New("NETWORK_CAPTURE_CARRIER_OWNER_CHANGED")
		}
		current.CarrierID = carrier.CarrierID
		return []store.Doc{{Kind: "ios_packet_capture", ID: id, Workspace: r.WorkspaceID, Expected: &revision, Value: current}}, nil
	})
	if err != nil {
		return r, err
	}
	r.CarrierID = carrier.CarrierID
	r.Plan.CarrierAddress = carrier.DeviceAddress
	r.Plan.IOSPacketTunnelPlan.CarrierAddress = carrier.DeviceAddress
	r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash, err = iosPacketPolicyHash(*r.Plan.IOSPacketTunnelPlan)
	if err != nil {
		return r, err
	}
	if manualReturn && (!slices.Contains(effective.Grant.Scope.ResourceKeys, iosPacketSourceKey(plan.SourceIdentity)) ||
		!slices.Contains(effective.Grant.Scope.ResourceKeys, iosPacketPolicyKey(r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash))) {
		return r, errors.New("IOS_PACKET_CAPTURE_MANUAL_POLICY_CHANGED")
	}
	r.Plan.PlanHash, err = iosPacketPlanHash(owner, *r.Plan.IOSPacketTunnelPlan)
	if err != nil {
		return r, err
	}
	r.LastRequestID, r.LastKind, r.Pending = store.ID("capture_prepare"), "prepare", true
	request := contracts.NativeNetworkCapturePrepareRequest{Platform: "ios", ProtocolVersion: contracts.NativeProtocolVersion, Owner: owner, RequestID: r.LastRequestID, IosPacketTunnelPlan: r.Plan.IOSPacketTunnelPlan, CarrierToken: token}
	if err = contracts.Validate("NativeNetworkCapturePrepareRequest", request); err != nil {
		return r, err
	}
	guards, err := s.guards(ctx, r, false)
	if err != nil {
		return r, err
	}
	s.n.mu.Lock()
	var admitted Session
	sessionRevision, loadErr := s.n.DB.GetInWorkspace(ctx, "network_session", session.SessionID, session.WorkspaceID, &admitted)
	if loadErr == nil && !sameSession(admitted, session) {
		loadErr = store.ErrConflict
	}
	if loadErr == nil {
		c, selectionErr := iosPacketEffectiveCapture(admitted, manualReturn)
		if selectionErr != nil {
			s.n.mu.Unlock()
			return r, selectionErr
		}
		c.Scope.ResourceKeys = slices.DeleteFunc(slices.Clone(c.Scope.ResourceKeys), func(key string) bool {
			return strings.HasPrefix(key, "ios-packet-source:") || strings.HasPrefix(key, "ios-packet-policy:")
		})
		c.Scope.ResourceKeys = append(c.Scope.ResourceKeys, iosPacketSourceKey(plan.SourceIdentity), iosPacketPolicyKey(r.Plan.IOSPacketTunnelPlan.AuthorizationPolicyHash))
		slices.Sort(c.Scope.ResourceKeys)
		c.Scope.ResourceKeys = slices.Compact(c.Scope.ResourceKeys)
		c.ScopeHash = captureHash(c.Scope)
		if manualReturn && c.ScopeHash != effective.ScopeHash {
			s.n.mu.Unlock()
			return r, errors.New("NETWORK_CAPTURE_MANUAL_SCOPE_CHANGED")
		}
		if c.Grant.ScopeHash != c.ScopeHash {
			c.Grant = contracts.NetworkCaptureGrant{}
		}
		c.Facts.IosPacketTunnelPlan = r.Plan.IOSPacketTunnelPlan
		c.Facts.IosPacketTunnelPlanHash = r.Plan.PlanHash
		c.UpdatedAt = store.Now()
		setIOSPacketEffectiveCapture(&admitted, c, manualReturn)
		guards[0] = store.Doc{Kind: "network_session", ID: session.SessionID, Workspace: session.WorkspaceID, Expected: &sessionRevision, Value: admitted}
		leaseDocs, leaseErr := s.configurationLeaseDocs(ctx, r)
		if leaseErr != nil {
			loadErr = leaseErr
		} else {
			guards = append(guards, leaseDocs...)
		}
		guards = append(guards, captureRootSourceDoc(admitted, b, id, owner.Generation, store.NetworkSourceIOSPacket))
		r.RootAdmitted = true
		if c.Grant.ScopeHash == c.ScopeHash && captureHash(c.Grant.Scope) == c.ScopeHash {
			r.Derivation = iosPacketDerivation(r, admitted, c)
		}
		if loadErr == nil {
			loadErr = s.saveGuarded(ctx, r, "network.ios_packet_capture_prepare_intent", nil, guards)
		}
		if loadErr == nil {
			if listener := s.n.listeners[session.SessionID]; listener != nil {
				listener.session = admitted
			}
		}
	}
	s.n.mu.Unlock()
	if loadErr != nil {
		return r, loadErr
	}
	unlock()
	unlock = func() {}
	result, callErr := s.config.Adapter.NetworkCapturePrepare(ctx, d, request)
	return s.receive(ctx, r, result, callErr)
}

func (s *IOSPacketCaptureService) save(ctx context.Context, r iosPacketCaptureRecord, event string, gap map[string]any) error {
	return s.saveGuarded(ctx, r, event, gap, nil)
}

func (s *IOSPacketCaptureService) saveGuarded(ctx context.Context, r iosPacketCaptureRecord, event string, gap map[string]any, guards []store.Doc) error {
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	_, rev, err := s.record(persist, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if err != nil {
		return err
	}
	data := iosPacketCaptureEvent(r)
	if gap != nil {
		event = "network.capture_gap"
		data = gap
	}
	return s.n.DB.Batch(persist, append(guards, store.Doc{Kind: "ios_packet_capture", ID: r.Plan.Owner.CaptureID, Workspace: r.WorkspaceID, Expected: &rev, Value: r}), event, r.BindingID, data)
}

func (s *IOSPacketCaptureService) receive(ctx context.Context, r iosPacketCaptureRecord, result contracts.NativeNetworkCaptureResult, callErr error) (iosPacketCaptureRecord, error) {
	unlock := s.lock(r.Plan.Owner.CaptureID)
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	current, _, readErr := s.record(persist, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if readErr != nil {
		return r, readErr
	}
	if current.Closed || current.SourceRetirement != nil || current.LastRequestID != r.LastRequestID || current.LastKind != r.LastKind {
		return current, store.ErrConflict
	}
	r = current
	previousHash := captureHash(r)
	if callErr != nil {
		r.ErrorCode = "IOS_PACKET_CAPTURE_NATIVE_UNCONFIRMED"
	} else if contracts.Validate("NativeNetworkCaptureResult", result) != nil || (contracts.NativeNetworkCaptureOwner{DeviceID: result.DeviceID, PreparationID: result.PreparationID, NetworkSessionID: result.NetworkSessionID, RouteID: result.RouteID, CaptureID: result.CaptureID, Generation: result.Generation}) != r.Plan.Owner {
		callErr = errors.New("IOS_PACKET_CAPTURE_RECEIPT_MISMATCH")
		r.ErrorCode = "IOS_PACKET_CAPTURE_NATIVE_INVALID"
	} else if result.State == "unknown" {
		r.ErrorCode = "IOS_PACKET_CAPTURE_NATIVE_UNKNOWN"
	} else if result.PlanHash != r.Plan.PlanHash || result.AppScopeApplied || len(result.ActualApps) != 0 || result.IosPacketTunnel == nil || r.Plan.IOSPacketTunnelPlan == nil || captureHash(result.IosPacketTunnel.SourceIdentity) != captureHash(r.Plan.IOSPacketTunnelPlan.SourceIdentity) || (r.Result.IosPacketTunnel != nil && r.Result.IosPacketTunnel.ProviderRunID != "" && r.Result.IosPacketTunnel.ProviderRunID != result.IosPacketTunnel.ProviderRunID) {
		callErr = errors.New("IOS_PACKET_CAPTURE_RECEIPT_MISMATCH")
		r.ErrorCode = "IOS_PACKET_CAPTURE_NATIVE_INVALID"
	} else {
		previous, e := captureSequence(r.EventHigh)
		high, herr := captureSequence(result.EventHighWatermark)
		if e != nil || herr != nil || high < previous || result.Operation.RequestID != r.LastRequestID || result.Operation.Kind != r.LastKind {
			callErr = errors.New("IOS_PACKET_CAPTURE_RECEIPT_MISMATCH")
			r.ErrorCode = "IOS_PACKET_CAPTURE_NATIVE_INVALID"
		} else {
			r.Result = result
			r.EventHigh = result.EventHighWatermark
			r.ErrorCode = ""

			r.Pending = result.Operation.State != "completed" && result.Operation.State != "failed"
			if result.Error != "" {
				r.ErrorCode = result.Error
			}
		}
	}
	var gap map[string]any
	if r.ErrorCode != "" {
		gap = iosPacketCaptureEvent(r)
		gap["reason"] = "ios_packet_native_capture_unconfirmed"
		gap["errorCode"] = r.ErrorCode
	}
	if captureHash(r) != previousHash || gap != nil {
		if err := s.save(ctx, r, "network.ios_packet_capture_observed", gap); err != nil {
			return r, errors.Join(callErr, err)
		}
	}
	if callErr != nil || result.State == "unknown" {
		return r, errors.Join(callErr, errors.New(r.ErrorCode))
	}
	unlock()
	locked = false
	return s.drain(ctx, r)
}

// Observation follows the current formally prepared transport, while the
// original capture owner and stop request remain immutable. This is not new
// capture admission: a different boot or physical device cannot read its proof.
func (s *IOSPacketCaptureService) observationDevice(ctx context.Context, r iosPacketCaptureRecord) (contracts.Device, error) {
	current, err := s.n.captureControlDevice(ctx, r.Device)
	if err != nil {
		return current, err
	}
	source, _, err := s.n.captureNativeSource(ctx, r.WorkspaceID, current)
	if err != nil {
		return current, err
	}
	if source.PreparationID != r.Plan.Owner.PreparationID {
		return current, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_OWNER_CHANGED")
	}
	return current, nil
}

func (s *IOSPacketCaptureService) status(ctx context.Context, r iosPacketCaptureRecord) (iosPacketCaptureRecord, error) {
	return s.captureStatus(ctx, r, false)
}

func (s *IOSPacketCaptureService) awaitConsent(ctx context.Context, r iosPacketCaptureRecord) (iosPacketCaptureRecord, error) {
	if !r.Pending || r.LastKind != "consent" {
		return r, nil
	}
	return s.captureStatus(ctx, r, true)
}

func (s *IOSPacketCaptureService) captureStatus(ctx context.Context, r iosPacketCaptureRecord, wait bool) (iosPacketCaptureRecord, error) {
	if r.SourceRetirement != nil {
		return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_IN_PROGRESS")
	}
	if r.Closed {
		return r, nil
	}
	if r.ObservationPending {
		var err error
		r, err = s.settleObservation(ctx, r)
		if err != nil {
			return r, err
		}
	}
	if r.LastRequestID == "" {
		return r, errors.New("IOS_PACKET_CAPTURE_PREPARATION_UNCONFIRMED")
	}

	observer, err := s.observationDevice(ctx, r)
	if err != nil {
		return r, err
	}
	result, err := s.config.Adapter.NetworkCaptureStatus(ctx, observer, r.Plan, contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: r.LastRequestID, WaitForSettlement: wait})
	var stopNotDispatched *providers.IOSAgentStopNotDispatched
	if errors.As(err, &stopNotDispatched) {
		return r, err
	}
	return s.receive(ctx, r, result, err)
}

func (s *IOSPacketCaptureService) mutate(ctx context.Context, r iosPacketCaptureRecord, kind, requestID string) (iosPacketCaptureRecord, error) {
	unlock := s.lock(r.Plan.Owner.CaptureID)
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	var loadErr error
	r, _, loadErr = s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if loadErr != nil {
		return r, loadErr
	}
	if r.Pending {
		return r, errors.New("IOS_PACKET_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if r.Closed || r.Plan.PlanHash == "" {
		return r, errors.New("IOS_PACKET_CAPTURE_RETIRED")
	}
	if r.Closing && kind != "stop" {
		return r, errors.New("IOS_PACKET_CAPTURE_RETIRED")
	}
	if r.LastRequestID == requestID {
		unlock()
		locked = false
		return s.status(ctx, r)
	}
	if r.StopRequestID != "" {
		if kind == "stop" {
			unlock()
			locked = false
			return s.status(ctx, r)
		}
		return r, errors.New("IOS_PACKET_CAPTURE_STOP_ALREADY_ADMITTED")
	}
	if kind != "stop" && (r.ErrorCode != "" || r.EngineInstance != s.config.EngineInstance) {
		return r, errors.New("IOS_PACKET_CAPTURE_RECONCILIATION_REQUIRED")
	}
	guards, guardErr := s.guards(ctx, r, kind == "stop")
	if guardErr != nil {
		return r, guardErr
	}
	if r.SourceRetirement != nil {
		return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_IN_PROGRESS")
	}
	var authorization *contracts.IOSConnectionAuthorization
	if kind != "stop" {
		authorization, guardErr = s.authorization(ctx, r)
		if guardErr != nil {
			return r, guardErr
		}
	}
	if kind != "stop" {
		var approved Session
		if _, err := s.n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Owner.NetworkSessionID, r.WorkspaceID, &approved); err != nil {
			return r, err
		}
		effective, selectionErr := iosPacketEffectiveCapture(approved, r.ManualReturn)
		if selectionErr != nil {
			return r, selectionErr
		}
		r.Derivation = iosPacketDerivation(r, approved, effective)
		leaseSession := approved
		leaseSession.Capture = effective
		leaseDocs, leaseErr := s.leaseAuthorizationDocs(ctx, r, leaseSession)
		if leaseErr != nil {
			return r, leaseErr
		}
		guards = append(guards, leaseDocs...)
	}
	if kind == "start" {
		if err := s.startCarrier(ctx, r); err != nil {
			return r, err
		}
	}
	carrier, carrierErr := s.n.captureControlDevice(ctx, r.Device)
	if carrierErr != nil {
		return r, carrierErr
	}
	r.LastRequestID, r.LastKind, r.Pending = requestID, kind, true
	if kind == "stop" {
		r.StopRequestID = requestID
		r.StopTimeoutMs = 0
		if end, ok := ctx.Deadline(); ok {
			r.StopTimeoutMs = max(0, time.Until(end).Milliseconds())
		}
	}
	if err := s.saveGuarded(ctx, r, "network.ios_packet_capture_"+kind+"_intent", nil, guards); err != nil {
		return r, err
	}
	unlock()
	locked = false
	q := contracts.NativeNetworkCaptureMutationRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: requestID, PlanHash: r.Plan.PlanHash}
	if kind == "consent" {
		q.IosConnectionAuthorization = authorization
	}
	var result contracts.NativeNetworkCaptureResult
	var err error
	switch kind {
	case "consent":
		result, err = s.config.Adapter.NetworkCaptureConsent(ctx, carrier, r.Plan, q)
	case "start":
		result, err = s.config.Adapter.NetworkCaptureStart(ctx, carrier, r.Plan, q)
	case "stop":
		result, err = s.config.Adapter.NetworkCaptureStop(ctx, carrier, r.Plan, contracts.NativeNetworkCaptureStopRequest{ProtocolVersion: q.ProtocolVersion, Owner: q.Owner, RequestID: q.RequestID, PlanHash: q.PlanHash, TimeoutMs: r.StopTimeoutMs})
	default:
		return r, errors.New("IOS_PACKET_CAPTURE_OPERATION_INVALID")
	}
	return s.receive(ctx, r, result, err)
}
