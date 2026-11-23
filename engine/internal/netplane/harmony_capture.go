package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/vpncarrier"
)

type HarmonyCaptureConfig struct {
	Adapter        providers.NetworkCaptureAdapter
	EngineInstance string
}
type HarmonyCaptureService struct {
	n      *Netplane
	config HarmonyCaptureConfig
	locks  sync.Map
}

// Private journal: the carrier token is never copied to a public Session,
// evidence or event. Public facts contain only exact native and route locators.
type harmonyCaptureRecord struct {
	WorkspaceID      string                               `json:"workspaceId"`
	BindingID        string                               `json:"bindingId"`
	EndpointID       string                               `json:"endpointId,omitempty"`
	RunID            string                               `json:"runId,omitempty"`
	AttemptID        string                               `json:"attemptId,omitempty"`
	PrincipalID      string                               `json:"principalId"`
	EngineInstance   string                               `json:"engineInstance"`
	CarrierID        string                               `json:"carrierId,omitempty"`
	HostProxyAddress string                               `json:"hostProxyAddress"`
	Device           contracts.Device                     `json:"device"`
	Route            contracts.ProxyRoute                 `json:"route"`
	Plan             providers.NetworkCapturePlan         `json:"plan"`
	Result           contracts.NativeNetworkCaptureResult `json:"result"`
	LastRequestID    string                               `json:"lastRequestId,omitempty"`
	LastKind         string                               `json:"lastKind,omitempty"`
	Pending          bool                                 `json:"pending"`
	StopRequestID    string                               `json:"stopRequestId,omitempty"`
	StopTimeoutMs    int64                                `json:"stopTimeoutMs"`
	EventAfter       string                               `json:"eventAfter"`
	EventHigh        string                               `json:"eventHigh"`
	Closed           bool                                 `json:"closed"`
	Closing          bool                                 `json:"closing"`
	ProofRef         string                               `json:"proofRef,omitempty"`
	ErrorCode        string                               `json:"errorCode,omitempty"`
	SourceRetirement *harmonySourceRetirement             `json:"sourceRetirement,omitempty"`
}
type harmonyCaptureOwner struct {
	DeviceID    string `json:"deviceId"`
	WorkspaceID string `json:"workspaceId"`
	CaptureID   string `json:"captureId"`
}

func harmonyPrepareRejectedBeforeAdmission(r harmonyCaptureRecord) bool {
	return r.LastKind == "prepare" && !r.Pending && r.ErrorCode != "" && r.Plan.PlanHash == "" && reflect.DeepEqual(r.Result, contracts.NativeNetworkCaptureResult{})
}

// A consent cancellation can be followed by a Stop whose terminal status was
// persisted after the host lost the operation reply. The native journal still
// gives one exact pre-admission proof: the current generation is closed, its
// finite journal is fully drained, its TUN and producers are retired, and the
// admission proof binds this capture's generation and plan. The terminal Stop
// may have been admitted under an earlier request ID; that ID is not the
// authority once the full terminal generation event is the observed answer.
// Treat that immutable result as terminal instead of reopening a source carrier
// that no longer exists merely to replay the same closure.
func harmonyCapturePreAdmissionClosed(r harmonyCaptureRecord) bool {
	proof := r.Result.AdmissionProof
	consent := r.Result.SystemConsent
	return r.StopRequestID != "" &&
		r.EventAfter != "" && r.EventAfter == r.EventHigh && r.EventHigh == r.Result.EventHighWatermark &&
		!reflect.DeepEqual(r.Result, contracts.NativeNetworkCaptureResult{}) &&
		r.Plan.PlanHash != "" && r.Result.PlanHash == r.Plan.PlanHash &&
		r.Result.State == "closed" && r.Result.TunClosed && r.Result.ProducersRetired &&
		r.Result.Error == "HARMONY_CAPTURE_CONSENT_ADMISSION_CANCELLED" &&
		proof != nil && proof.Basis == "fenced_before_admission" &&
		proof.Generation == r.Plan.Owner.Generation && proof.PlanHash == r.Plan.PlanHash &&
		proof.StopRequestID != "" &&
		consent != nil && consent.RequestID != "" &&
		r.Result.Operation.Kind == "consent" && r.Result.Operation.State == "failed" &&
		r.Result.Operation.RequestID == consent.RequestID
}

func (n *Netplane) ConfigureHarmonyCapture(c HarmonyCaptureConfig) error {
	if c.Adapter == nil || c.EngineInstance == "" {
		return errors.New("HARMONY_CAPTURE_CONFIGURATION_REQUIRED")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.HarmonyCapture != nil {
		return errors.New("HARMONY_CAPTURE_ALREADY_CONFIGURED")
	}
	n.HarmonyCapture = &HarmonyCaptureService{n: n, config: c}
	return nil
}
func (s *HarmonyCaptureService) lock(id string) func() {
	v, _ := s.locks.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}
func (s *HarmonyCaptureService) record(ctx context.Context, workspace, id string) (r harmonyCaptureRecord, revision int64, err error) {
	revision, err = s.n.DB.GetInWorkspace(ctx, "harmony_capture", id, workspace, &r)
	if err == nil && (r.WorkspaceID != workspace || r.Plan.Platform != "harmony" || r.Plan.Owner.CaptureID != id || r.Plan.Owner.DeviceID != r.Device.DeviceID || contracts.Validate("NativeNetworkCaptureOwner", r.Plan.Owner) != nil || r.Plan.Owner.RouteID != r.Route.RouteID || r.Route.SessionID != r.Plan.Owner.NetworkSessionID || r.Route.DeviceID != r.Device.DeviceID || r.Route.ProxyAddress != r.Plan.ProxyAddress || r.Plan.UnderlyingNetworkHandle != "" || r.EngineInstance == "") {
		err = errors.New("HARMONY_CAPTURE_STORED_OWNER_MISMATCH")
	}
	return
}
func harmonyCaptureResource(r harmonyCaptureRecord) contracts.ResourceClosure {
	resource := contracts.ResourceClosure{ResourceID: r.Plan.Owner.CaptureID + ":vpn", Kind: "harmony_vpn_capture", OwnerScope: "network_session", OwnerID: r.Plan.Owner.NetworkSessionID, DeviceID: r.Device.DeviceID, Critical: true, Status: "pending", Metadata: map[string]any{"captureId": r.Plan.Owner.CaptureID, "sessionId": r.Plan.Owner.NetworkSessionID, "bindingId": r.BindingID, "routeId": r.Plan.Owner.RouteID, "generation": r.Plan.Owner.Generation, "engineInstance": r.EngineInstance}}
	if r.AttemptID != "" {
		resource.OwnerScope, resource.OwnerID, resource.RequiredForVerdict = "attempt", r.AttemptID, true
	}
	return resource
}
func harmonyCaptureEvent(r harmonyCaptureRecord) map[string]any {
	return map[string]any{"captureSourceId": r.Plan.Owner.CaptureID, "captureId": r.Plan.Owner.CaptureID, "sessionId": r.Plan.Owner.NetworkSessionID, "bindingId": r.BindingID, "deviceId": r.Device.DeviceID, "generation": r.Plan.Owner.Generation, "carrierId": r.CarrierID}
}

func captureDeviceGuard(d contracts.Device) store.Doc {
	return store.Doc{Kind: "device", ID: d.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var actual contracts.Device
		if err := contracts.DecodeJSON(raw, &actual); err != nil {
			return err
		}
		if actual.DeviceID != d.DeviceID || actual.Platform != d.Platform || actual.Kind != d.Kind || actual.PreparationID != d.PreparationID || actual.PlatformIdentityRef != d.PlatformIdentityRef || actual.DebugTarget != d.DebugTarget || actual.BootIdentity != d.BootIdentity || actual.ConnectionGeneration != d.ConnectionGeneration || !capturePresenceAllowsControlProof(actual) || actual.Fenced {
			return errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
		}
		return nil
	}}
}

func (s *HarmonyCaptureService) routing(ctx context.Context, session Session) (contracts.Device, contracts.NativeNetworkCaptureRoutingResult, error) {
	var d contracts.Device
	if _, err := s.n.DB.Get(ctx, "device", session.DeviceID, &d); err != nil {
		return d, contracts.NativeNetworkCaptureRoutingResult{}, err
	}
	if session.Capture.Facts.NativeCaptureID != "" {
		r, _, err := s.record(ctx, session.WorkspaceID, session.Capture.Facts.NativeCaptureID)
		if err != nil {
			return d, contracts.NativeNetworkCaptureRoutingResult{}, err
		}
		if _, err = s.n.captureControlDevice(ctx, r.Device); err != nil {
			return d, contracts.NativeNetworkCaptureRoutingResult{}, err
		}
	} else if d.ConnectionGeneration != boundConnectionGeneration(session) {
		return d, contracts.NativeNetworkCaptureRoutingResult{}, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	if d.Platform != "harmony" || d.PreparationID == "" || !capturePresenceAllowsControlProof(d) || d.Fenced || d.PlatformIdentityRef != session.Capture.Scope.DeviceIdentity || d.BootIdentity != session.Capture.Scope.BootIdentity {
		return d, contracts.NativeNetworkCaptureRoutingResult{}, errors.New("NETWORK_CAPTURE_DEVICE_IDENTITY_CHANGED")
	}
	a, ok := s.config.Adapter.(providers.NetworkCaptureRoutingAdapter)
	if !ok {
		return d, contracts.NativeNetworkCaptureRoutingResult{}, errors.New("HARMONY_CAPTURE_ROUTING_UNAVAILABLE")
	}
	source, _, sourceErr := s.n.captureNativeSource(ctx, session.WorkspaceID, d)
	if sourceErr != nil {
		return d, contracts.NativeNetworkCaptureRoutingResult{}, sourceErr
	}
	r, err := a.NetworkCaptureRouting(ctx, d, contracts.NativeNetworkCaptureRoutingRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: d.DeviceID, PreparationID: source.PreparationID})
	return d, r, err
}

// Prepare records the sole device owner before reserving a route or admitting
// Native Prepare. A crash at any boundary retains a concrete cleanup journal.
func (s *HarmonyCaptureService) Prepare(ctx context.Context, session Session, b contracts.Binding, apps []string) (r harmonyCaptureRecord, err error) {
	if s.n.Routes == nil {
		return r, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	d, routing, err := s.routing(ctx, session)
	if err != nil {
		return r, err
	}
	routeID := session.RouteID
	if b.AttemptID != "" {
		var e contracts.NetworkAttemptEndpoint
		if _, err = s.n.DB.GetInWorkspace(ctx, "network_endpoint", b.EndpointID, session.WorkspaceID, &e); err != nil {
			return r, err
		}
		if e.BindingID != b.BindingID || e.RunID != session.Owner.RunID || e.AttemptID != b.AttemptID || e.State != "active" {
			return r, errors.New("NETWORK_ENDPOINT_OWNER_CHANGED")
		}
		routeID = e.RouteID
	}
	route, err := s.n.Routes.GetReady(ctx, session.WorkspaceID, routeID, d.DeviceID)
	if err != nil {
		return r, err
	}
	source, sourceGuards, err := s.n.captureNativeSource(ctx, session.WorkspaceID, d)
	if err != nil {
		return r, err
	}
	process, err := captureNativeProcess(source)
	if err != nil || source.State != "completed" || process.Status == "closed" || routing.PreparationID != source.PreparationID {
		return r, errors.New("HARMONY_CAPTURE_NATIVE_SOURCE_NOT_READY")
	}
	captureHosts, err := s.n.captureHostAddresses(ctx, session.WorkspaceID, d)
	if err != nil {
		return r, err
	}
	id := store.ID("harmony_capture")
	owner := contracts.NativeNetworkCaptureOwner{DeviceID: d.DeviceID, PreparationID: source.PreparationID, NetworkSessionID: session.SessionID, RouteID: route.RouteID, CaptureID: id, Generation: store.ID("capture_generation")}
	token, err := vpncarrier.NewToken()
	if err != nil {
		return r, err
	}
	r = harmonyCaptureRecord{WorkspaceID: session.WorkspaceID, BindingID: b.BindingID, EndpointID: b.EndpointID, AttemptID: b.AttemptID, PrincipalID: sessionPrincipal(session), EngineInstance: s.config.EngineInstance, Device: d, Route: route, HostProxyAddress: route.HostAddress, Plan: providers.NetworkCapturePlan{Platform: "harmony", Owner: owner, AppIDs: slices.Clone(apps), ProxyAddress: route.ProxyAddress, DNSAddress: routing.DnsAddress, CaptureHostAddresses: captureHosts, NetworkID: routing.NetworkID, CarrierToken: token}, EventAfter: "0", EventHigh: "0"}
	if b.OwnerScope == "run" {
		r.RunID = b.OwnerID
	}
	s.n.mu.Lock()
	var current Session
	sr, err := s.n.DB.GetInWorkspace(ctx, "network_session", session.SessionID, session.WorkspaceID, &current)
	if err == nil && !sameSession(current, session) {
		err = store.ErrConflict
	}
	var old harmonyCaptureOwner
	or, oe := s.n.DB.Get(ctx, "harmony_capture_owner", d.DeviceID, &old)
	od := store.Doc{Kind: "harmony_capture_owner", ID: d.DeviceID, Value: harmonyCaptureOwner{DeviceID: d.DeviceID, WorkspaceID: r.WorkspaceID, CaptureID: id}}
	if errors.Is(oe, store.ErrNotFound) {
		od.CreateOnly = true
	} else if oe != nil {
		err = oe
	} else if old.CaptureID != "" || old.WorkspaceID != "" {
		err = errors.New("HARMONY_CAPTURE_DEVICE_BUSY")
	} else {
		od.Expected = &or
	}
	if err == nil {
		current.Capture.Facts.NativeCaptureID = id
		current.Capture.Facts.AdmissionProof, current.Capture.Facts.SystemConsent = nil, nil
		docs := []store.Doc{captureDeviceGuard(d), od, {Kind: "network_session", ID: session.SessionID, Workspace: r.WorkspaceID, Expected: &sr, Value: current}, {Kind: "harmony_capture", ID: id, Workspace: r.WorkspaceID, CreateOnly: true, Value: r}, {Kind: "closure", ID: harmonyCaptureResource(r).ResourceID, Workspace: r.WorkspaceID, CreateOnly: true, Value: harmonyCaptureResource(r)}}
		docs = append(docs, sourceGuards...)
		docs = append(docs, captureRootSourceDoc(current, b, id, owner.Generation, store.NetworkSourceHarmonyNative))
		if r.AttemptID != "" {
			docs = append(docs, store.Doc{Kind: "harmony_attempt_capture", ID: r.AttemptID, Workspace: r.WorkspaceID, CreateOnly: true, Value: map[string]string{"captureId": id, "bindingId": b.BindingID, "runId": r.RunID}})
		}
		err = s.n.DB.Batch(ctx, docs, "network.harmony_capture_reserved", b.BindingID, harmonyCaptureEvent(r))
		if err == nil {
			session = current
			if l := s.n.listeners[session.SessionID]; l != nil {
				l.session = current
			}
		}
	}
	s.n.mu.Unlock()
	if err != nil {
		return r, err
	}
	unlock := s.lock(id)
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	latest, _, loadErr := s.record(ctx, r.WorkspaceID, id)
	if loadErr != nil {
		return r, loadErr
	}
	if latest.Closed || latest.Closing {
		return latest, errors.New("HARMONY_CAPTURE_RETIRED")
	}
	r = latest
	c, err := s.n.reserveCaptureCarrier(ctx, session, b, d, route, owner)
	if err != nil {
		return r, err
	}
	r.CarrierID = c.CarrierID
	if _, err = s.n.Routes.PrepareCarrier(ctx, session, d, c); err != nil {
		return r, err
	}
	r.Plan.CarrierAddress = c.DeviceAddress
	r.LastRequestID, r.LastKind, r.Pending = store.ID("capture_prepare"), "prepare", true
	q := contracts.NativeNetworkCapturePrepareRequest{Platform: "harmony", ProtocolVersion: contracts.NativeProtocolVersion, Owner: owner, RequestID: r.LastRequestID, AppIDs: apps, ProxyAddress: r.Plan.ProxyAddress, DnsAddress: r.Plan.DNSAddress, CaptureHostAddresses: captureHostAddressesField(r.Plan.CaptureHostAddresses), NetworkID: r.Plan.NetworkID, CarrierAddress: r.Plan.CarrierAddress, CarrierToken: r.Plan.CarrierToken}
	if err = contracts.Validate("NativeNetworkCapturePrepareRequest", q); err != nil {
		return r, err
	}
	guards, guardErr := s.guards(ctx, r, false)
	if guardErr != nil {
		return r, guardErr
	}
	if err = s.saveGuarded(ctx, r, "network.harmony_capture_prepare_intent", nil, guards); err != nil {
		return r, err
	}
	unlock()
	locked = false
	result, callErr := s.config.Adapter.NetworkCapturePrepare(ctx, d, q)
	return s.receive(ctx, r, result, callErr)
}

func (s *HarmonyCaptureService) save(ctx context.Context, r harmonyCaptureRecord, event string, gap map[string]any) error {
	return s.saveGuarded(ctx, r, event, gap, nil)
}

func (s *HarmonyCaptureService) saveGuarded(ctx context.Context, r harmonyCaptureRecord, event string, gap map[string]any, guards []store.Doc) error {
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	_, rev, err := s.record(persist, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if err != nil {
		return err
	}
	data := harmonyCaptureEvent(r)
	if gap != nil {
		event = "network.capture_gap"
		data = gap
	}
	return s.n.DB.Batch(persist, append(guards, store.Doc{Kind: "harmony_capture", ID: r.Plan.Owner.CaptureID, Workspace: r.WorkspaceID, Expected: &rev, Value: r}), event, r.BindingID, data)
}

func (s *HarmonyCaptureService) receive(ctx context.Context, r harmonyCaptureRecord, result contracts.NativeNetworkCaptureResult, callErr error) (harmonyCaptureRecord, error) {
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
	if current.Closed || current.LastRequestID != r.LastRequestID || current.LastKind != r.LastKind {
		return current, store.ErrConflict
	}
	r = current
	previousHash := captureHash(r)
	if callErr != nil {
		r.ErrorCode = "HARMONY_CAPTURE_NATIVE_UNCONFIRMED"
		var protocol *providers.ProtocolError
		var transport *providers.TransportError
		if r.LastKind == "prepare" && r.Plan.PlanHash == "" && errors.As(callErr, &protocol) && !errors.As(callErr, &transport) {
			// Protocol validation happens before dispatch and is terminal even
			// when no native plan exists. Transport errors remain pending unless
			// they prove no bytes were written.
			r.Pending = false
		}
	} else if result.State == "unknown" {
		r.ErrorCode = "HARMONY_CAPTURE_NATIVE_UNKNOWN"
	} else {
		previous, e := captureSequence(r.EventHigh)
		high, herr := captureSequence(result.EventHighWatermark)
		if e != nil || herr != nil || high < previous || result.Operation.RequestID != r.LastRequestID || result.Operation.Kind != r.LastKind {
			callErr = errors.New("HARMONY_CAPTURE_RECEIPT_MISMATCH")
			r.ErrorCode = "HARMONY_CAPTURE_NATIVE_INVALID"
		} else {
			r.Result = result
			r.EventHigh = result.EventHighWatermark
			r.ErrorCode = ""
			if r.Plan.PlanHash == "" {
				r.Plan.PlanHash = result.PlanHash
				r.Plan.ActualApps = slices.Clone(result.ActualApps)
			}
			r.Pending = result.Operation.State != "completed" && result.Operation.State != "failed"
			if result.Error != "" {
				r.ErrorCode = result.Error
			}
		}
	}
	var gap map[string]any
	if r.ErrorCode != "" {
		gap = harmonyCaptureEvent(r)
		gap["reason"] = "harmony_native_capture_unconfirmed"
		gap["errorCode"] = r.ErrorCode
	}
	if captureHash(r) != previousHash || gap != nil {
		if err := s.save(ctx, r, "network.harmony_capture_observed", gap); err != nil {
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
func (s *HarmonyCaptureService) observationDevice(ctx context.Context, r harmonyCaptureRecord) (contracts.Device, error) {
	var current contracts.Device
	_, err := s.n.DB.Get(ctx, "device", r.Device.DeviceID, &current)
	if err != nil {
		return current, err
	}
	expectedBoot := r.Device.BootIdentity
	sourceRequest, _ := ctx.Value(sourceCaptureObservationKey{}).(string)
	if q := r.SourceRetirement; q != nil && q.OSRetirement != nil && sourceRequest == q.RequestID && current.PreparationID != q.Controller.PreparationID {
		if q.OSRetirement.FenceController == nil || q.RetirementController == nil || !sameHarmonyRetirementController(*q.OSRetirement.FenceController, *q.RetirementController) || !sameHarmonyRetirementController(*q.OSRetirement.FenceController, current) {
			return current, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		// A completed current controller is admitted only after the original OS
		// producers and preparation retired. Its hello boot is not the old boot.
		if _, err := s.n.harmonyRunRetirementControllerGuards(ctx, r, current); err != nil {
			return current, err
		}
		expectedBoot = q.OSRetirement.FenceController.BootIdentity
	}
	if current.DeviceID != r.Device.DeviceID || current.Platform != "harmony" || current.Kind != r.Device.Kind || r.Device.PlatformIdentityRef == "" || current.PlatformIdentityRef != r.Device.PlatformIdentityRef || expectedBoot == "" || current.BootIdentity != expectedBoot {
		return current, errors.New("HARMONY_CAPTURE_OBSERVATION_IDENTITY_CHANGED")
	}
	cleanup, cleanupOK := ctx.Value(preparationCaptureObservationKey{}).(preparationCaptureObservation)
	cleanupOK = cleanupOK && cleanup.Record.PreparationID == current.PreparationID && cleanup.Record.DeviceID == current.DeviceID && cleanup.Record.State == "closing" && cleanup.Device.ConnectionGeneration == current.ConnectionGeneration && cleanup.Device.SessionID == current.SessionID && cleanup.Device.PlatformIdentityRef == current.PlatformIdentityRef && cleanup.Device.BootIdentity == current.BootIdentity
	sourceOK := false
	if q := r.SourceRetirement; q != nil && sourceRequest == q.RequestID {
		matches := func(d contracts.Device) bool {
			return d.PreparationID == current.PreparationID && d.ConnectionGeneration == current.ConnectionGeneration && d.SessionID == current.SessionID && d.PlatformIdentityRef == current.PlatformIdentityRef && d.BootIdentity == current.BootIdentity
		}
		sourceOK = matches(q.Controller) || q.RetirementController != nil && matches(*q.RetirementController)
	}
	// A cancelled Attempt can finish retiring its original source behind the
	// device fence while the original physical control carrier is still bound.
	attemptCleanupOK := r.attemptCleanup(ctx) && current.Kind == "physical" && current.ConnectionGeneration == r.Device.ConnectionGeneration
	if current.PreparationID == "" || current.ConnectionGeneration == "" || !capturePresenceAllowsControlProof(current) || current.Fenced && !cleanupOK && !sourceOK && !attemptCleanupOK || current.PreparationID != r.Device.PreparationID && !sourceOK {
		return current, errors.New("HARMONY_CAPTURE_OBSERVATION_NOT_PREPARED")
	}
	source, _, err := s.n.captureNativeSource(ctx, r.WorkspaceID, current)
	if err != nil {
		return current, err
	}
	if q := r.SourceRetirement; sourceOK && q.RetirementController != nil && q.RetirementController.PreparationID == current.PreparationID {
		if source.PreparationID == r.Plan.Owner.PreparationID {
			return current, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
	} else if source.PreparationID != r.Plan.Owner.PreparationID {
		return current, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_OWNER_CHANGED")
	}
	return current, nil
}

func (s *HarmonyCaptureService) status(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
	return s.captureStatus(ctx, r, false)
}

func (s *HarmonyCaptureService) awaitConsent(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
	if !r.Pending || r.LastKind != "consent" {
		return r, nil
	}
	return s.captureStatus(ctx, r, true)
}

func (s *HarmonyCaptureService) captureStatus(ctx context.Context, r harmonyCaptureRecord, wait bool) (harmonyCaptureRecord, error) {
	if r.Closed || r.LastRequestID == "" {
		return r, nil
	}
	if sourceRetirementComplete(r) {
		// Native producers cannot change this retained final result. A later
		// controller transport may already be closed; only unread events still
		// need that transport before the capture slot can retire.
		return s.drain(ctx, r)
	}
	observer, err := s.observationDevice(ctx, r)
	if err != nil {
		return r, err
	}
	result, err := s.config.Adapter.NetworkCaptureStatus(ctx, observer, r.Plan, contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: r.LastRequestID, WaitForSettlement: wait})
	return s.receive(ctx, r, result, err)
}

func (s *HarmonyCaptureService) mutate(ctx context.Context, r harmonyCaptureRecord, kind, requestID string) (harmonyCaptureRecord, error) {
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
	cancelConsent := kind == "stop" && r.LastKind == "consent" && r.Plan.PlanHash != ""
	if r.Pending && !cancelConsent {
		return r, errors.New("HARMONY_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if r.Closed || r.Plan.PlanHash == "" {
		return r, errors.New("HARMONY_CAPTURE_RETIRED")
	}
	if r.SourceRetirement != nil {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_RETIREMENT_IN_PROGRESS")
	}
	if r.Closing && kind != "stop" {
		return r, errors.New("HARMONY_CAPTURE_RETIRED")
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
		return r, errors.New("HARMONY_CAPTURE_STOP_ALREADY_ADMITTED")
	}
	if kind != "stop" && (r.ErrorCode != "" || r.EngineInstance != s.config.EngineInstance) {
		return r, errors.New("HARMONY_CAPTURE_RECONCILIATION_REQUIRED")
	}
	guards, guardErr := s.guards(ctx, r, kind == "stop")
	if guardErr != nil {
		return r, guardErr
	}
	if kind == "start" {
		if err := s.n.startCaptureCarrier(ctx, r); err != nil {
			return r, err
		}
	}
	var carrier contracts.Device
	var carrierErr error
	if kind == "stop" && r.attemptCleanup(ctx) {
		carrier, carrierErr = s.observationDevice(ctx, r)
		guards = append(guards, store.DeviceBindingGuard(carrier))
	} else {
		carrier, carrierErr = s.n.captureControlDevice(ctx, r.Device)
	}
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
	if err := s.saveGuarded(ctx, r, "network.harmony_capture_"+kind+"_intent", nil, guards); err != nil {
		return r, err
	}
	unlock()
	locked = false
	q := contracts.NativeNetworkCaptureMutationRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: requestID, PlanHash: r.Plan.PlanHash}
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
		return r, errors.New("HARMONY_CAPTURE_OPERATION_INVALID")
	}
	return s.receive(ctx, r, result, err)
}
