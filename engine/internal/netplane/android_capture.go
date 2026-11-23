package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type AndroidCaptureConfig struct {
	Adapter        providers.NetworkCaptureAdapter
	EngineInstance string
}

type AndroidCaptureService struct {
	n      *Netplane
	config AndroidCaptureConfig
}

// Native plans and operation admissions are private durable state. The public
// receipt never attributes proxy payloads or a connection to a proven App UID.
type androidCaptureRecord struct {
	Capture          contracts.AndroidNetworkCapture `json:"capture"`
	Ownership        androidCaptureOwnership         `json:"ownership"`
	Device           contracts.Device                `json:"device"`
	Route            contracts.ProxyRoute            `json:"route"`
	Plan             providers.NetworkCapturePlan    `json:"plan"`
	LastRequestID    string                          `json:"lastRequestId"`
	LastKind         string                          `json:"lastKind"`
	Pending          bool                            `json:"pending"`
	SourceRetirement *androidSourceRetirement        `json:"sourceRetirement,omitempty"`
}

// Ownership is admitted, never inferred from a listener's current binding.
// Both scopes share the device owner, native journal and retirement proof.
type androidCaptureOwnership struct {
	Kind       string                          `json:"kind"`
	RunID      string                          `json:"runId,omitempty"`
	AttemptID  string                          `json:"attemptId,omitempty"`
	EndpointID string                          `json:"endpointId,omitempty"`
	BindingID  string                          `json:"bindingId"`
	RouteID    string                          `json:"routeId"`
	Client     contracts.NetworkEndpointClient `json:"client"`
}

type androidCaptureOwner struct {
	DeviceID    string `json:"deviceId"`
	CaptureID   string `json:"captureId"`
	WorkspaceID string `json:"workspaceId"`
}

type androidCaptureRequest struct {
	CaptureID   string `json:"captureId"`
	PrincipalID string `json:"principalId"`
	WorkspaceID string `json:"workspaceId"`
	RequestID   string `json:"requestId"`
	Kind        string `json:"kind"`
	Hash        string `json:"hash"`
}

// Only created after the uncertainty and resource fence are durably saved.
// Recovery may isolate it to this device; a storage error never has this type.
type androidCaptureUncertainty struct{ cause error }

func (e *androidCaptureUncertainty) Error() string { return "ANDROID_CAPTURE_UNCONFIRMED" }
func (e *androidCaptureUncertainty) Unwrap() error { return e.cause }

type androidCaptureNativeReadError struct{ cause error }

func (e *androidCaptureNativeReadError) Error() string {
	return "ANDROID_CAPTURE_NATIVE_READ_UNCONFIRMED"
}
func (e *androidCaptureNativeReadError) Unwrap() error { return e.cause }

func (n *Netplane) ConfigureAndroidCapture(config AndroidCaptureConfig) error {
	if config.Adapter == nil || config.EngineInstance == "" {
		return errors.New("ANDROID_CAPTURE_CONFIGURATION_REQUIRED")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.AndroidCapture != nil {
		return errors.New("ANDROID_CAPTURE_ALREADY_CONFIGURED")
	}
	n.AndroidCapture = &AndroidCaptureService{n: n, config: config}
	return nil
}

func captureRequestKey(principal, workspace, request string) string {
	b, _ := json.Marshal([]string{principal, workspace, request})
	return digest.Hash(b)
}

func captureHash(value any) string {
	b, _ := json.Marshal(value)
	return digest.Hash(b)
}

func captureResource(r androidCaptureRecord) contracts.ResourceClosure {
	c := r.Capture
	ownerID := c.SessionID
	if r.Ownership.Kind == "attempt" {
		ownerID = r.Ownership.AttemptID
	}
	return contracts.ResourceClosure{ResourceID: c.ResourceID, Kind: "android_vpn_capture", OwnerScope: r.Ownership.Kind, OwnerID: ownerID, DeviceID: c.Owner.DeviceID, Critical: true, RequiredForVerdict: r.Ownership.Kind == "attempt", Status: "pending", Metadata: map[string]any{"captureId": c.CaptureID, "sessionId": c.SessionID, "bindingId": c.BindingID, "routeId": c.Owner.RouteID, "preparationId": c.Owner.PreparationID, "generation": c.Owner.Generation, "engineInstance": c.EngineInstance, "principalId": c.PrincipalID, "ownerKind": r.Ownership.Kind, "runId": r.Ownership.RunID, "attemptId": r.Ownership.AttemptID, "endpointId": r.Ownership.EndpointID, "appId": r.Ownership.Client.AppID, "definitionHash": r.Ownership.Client.DefinitionHash, "clientGeneration": r.Ownership.Client.ClientGeneration}}
}

func (s *AndroidCaptureService) record(ctx context.Context, workspace, id string) (r androidCaptureRecord, revision int64, err error) {
	revision, err = s.n.DB.GetInWorkspace(ctx, "android_capture", id, workspace, &r)
	if err == nil && (r.Capture.CaptureID != id || r.Capture.WorkspaceID != workspace || r.Capture.Owner != r.Plan.Owner || r.Capture.Owner.CaptureID != id || r.Capture.Owner.DeviceID != r.Device.DeviceID || r.Capture.Owner.PreparationID == "" || r.Capture.Owner.NetworkSessionID != r.Capture.SessionID || !slices.Equal(r.Capture.AppIDs, r.Plan.AppIDs)) {
		err = errors.New("ANDROID_CAPTURE_STORED_OWNER_MISMATCH")
	}
	if err == nil && !validCaptureOwnership(r) {
		err = errors.New("ANDROID_CAPTURE_STORED_OWNER_MISMATCH")
	}
	if err == nil {
		err = contracts.Validate("AndroidNetworkCapture", r.Capture)
	}
	return
}

func captureAuthorize(p authz.Principal, workspace, scope string) error {
	if p.ID == "" || p.Revoked {
		return errors.New("FORBIDDEN")
	}
	return p.Require(scope, workspace, false)
}

func (s *AndroidCaptureService) owned(ctx context.Context, p authz.Principal, workspace, id, scope string) (androidCaptureRecord, int64, error) {
	if err := captureAuthorize(p, workspace, scope); err != nil {
		return androidCaptureRecord{}, 0, err
	}
	r, revision, err := s.record(ctx, workspace, id)
	if err == nil && (r.Ownership.Kind != "manual" || r.Capture.PrincipalID != p.ID) {
		err = errors.New("ANDROID_CAPTURE_PRINCIPAL_MISMATCH")
	}
	return r, revision, err
}

// request is an indexed immutable admission. Its existence never authorizes a
// second native dispatch, including an admission whose reply was lost.
func (s *AndroidCaptureService) request(ctx context.Context, p, ws, id, kind, hash string) (androidCaptureRecord, bool, error) {
	if id == "" {
		return androidCaptureRecord{}, false, errors.New("ANDROID_CAPTURE_REQUEST_ID_REQUIRED")
	}
	var q androidCaptureRequest
	_, err := s.n.DB.GetInWorkspace(ctx, "android_capture_request", captureRequestKey(p, ws, id), ws, &q)
	if errors.Is(err, store.ErrNotFound) {
		return androidCaptureRecord{}, false, nil
	}
	if err != nil {
		return androidCaptureRecord{}, false, err
	}
	if q.PrincipalID != p || q.WorkspaceID != ws || q.RequestID != id || q.Kind != kind || q.Hash != hash {
		return androidCaptureRecord{}, false, errors.New("ANDROID_CAPTURE_REQUEST_CONFLICT")
	}
	r, _, err := s.record(ctx, ws, q.CaptureID)
	return r, true, err
}

func captureRequestDoc(r androidCaptureRecord, id, kind, hash string) store.Doc {
	c := r.Capture
	return store.Doc{Kind: "android_capture_request", ID: captureRequestKey(c.PrincipalID, c.WorkspaceID, id), Workspace: c.WorkspaceID, CreateOnly: true, Value: androidCaptureRequest{CaptureID: c.CaptureID, PrincipalID: c.PrincipalID, WorkspaceID: c.WorkspaceID, RequestID: id, Kind: kind, Hash: hash}}
}

func (s *AndroidCaptureService) Prepare(ctx context.Context, p authz.Principal, workspace, sessionID, requestID string, appIDs []string, dns, underlying string) (contracts.AndroidNetworkCapture, error) {
	if err := captureAuthorize(p, workspace, "network.manual"); err != nil {
		return contracts.AndroidNetworkCapture{}, err
	}
	apps := append([]string(nil), appIDs...)
	slices.Sort(apps)
	var session Session
	if _, err := s.n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return contracts.AndroidNetworkCapture{}, err
	}
	var device contracts.Device
	if _, err := s.n.DB.Get(ctx, "device", session.DeviceID, &device); err != nil {
		return contracts.AndroidNetworkCapture{}, err
	}
	captureHosts, err := s.n.captureHostAddresses(ctx, workspace, device)
	if err != nil {
		return contracts.AndroidNetworkCapture{}, err
	}
	hash := captureHash([]any{sessionID, apps, dns, underlying, captureHosts})
	s.n.mu.Lock()
	prior, exists, err := s.request(ctx, p.ID, workspace, requestID, "prepare", hash)
	s.n.mu.Unlock()
	if err != nil || exists {
		return prior.Capture, err
	}
	// Verify the actual route carrier before claiming; the claim below guards
	// the same exact durable route and listener again in its single CAS.
	if s.n.Routes == nil {
		return contracts.AndroidNetworkCapture{}, errors.New("PROXY_ROUTE_MANAGER_UNAVAILABLE")
	}
	route, err := s.n.Routes.GetReady(ctx, workspace, session.RouteID, session.DeviceID)
	if err != nil {
		return contracts.AndroidNetworkCapture{}, err
	}
	ctx, _, err = s.n.proveAndroidCaptureCarrier(ctx, session)
	if err != nil {
		return contracts.AndroidNetworkCapture{}, err
	}
	s.n.mu.Lock()
	prior, exists, err = s.request(ctx, p.ID, workspace, requestID, "prepare", hash)
	if err != nil || exists {
		s.n.mu.Unlock()
		return prior.Capture, err
	}
	r, docs, err := s.prepareLocked(ctx, p, workspace, sessionID, requestID, apps, dns, underlying, captureHosts, route)
	if err == nil {
		docs = append(docs, captureRequestDoc(r, requestID, "prepare", hash))
		err = s.n.DB.Batch(ctx, docs, "network.android_capture_prepare_intent", r.Capture.CaptureID, captureEvent(r))
	}
	if err == nil {
		s.n.listeners[sessionID].session.Capture.Facts.NativeCaptureID = r.Capture.CaptureID
	}
	s.n.mu.Unlock()
	if err != nil {
		return contracts.AndroidNetworkCapture{}, err
	}
	result, callErr := s.config.Adapter.NetworkCapturePrepare(ctx, r.Device, contracts.NativeNetworkCapturePrepareRequest{Platform: "android", ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: requestID, AppIDs: apps, ProxyAddress: r.Plan.ProxyAddress, DnsAddress: dns, CaptureHostAddresses: captureHostAddressesField(r.Plan.CaptureHostAddresses), UnderlyingNetworkHandle: underlying})
	return s.receive(ctx, r, 1, result, callErr)
}

func captureEvent(r androidCaptureRecord) map[string]any {
	c := r.Capture
	return map[string]any{"captureSourceId": c.CaptureID, "captureId": c.CaptureID, "sessionId": c.SessionID, "bindingId": c.BindingID, "deviceId": c.Owner.DeviceID, "routeId": c.Owner.RouteID, "state": c.State, "eventAfter": c.EventAfter, "eventHigh": c.EventHigh}
}

func (s *AndroidCaptureService) Consent(ctx context.Context, p authz.Principal, workspace, id, requestID string) (contracts.AndroidNetworkCapture, error) {
	return s.mutate(ctx, p, workspace, id, requestID, "consent", 0, false)
}
func (s *AndroidCaptureService) Start(ctx context.Context, p authz.Principal, workspace, id, requestID string) (contracts.AndroidNetworkCapture, error) {
	return s.mutate(ctx, p, workspace, id, requestID, "start", 0, false)
}
func (s *AndroidCaptureService) Stop(ctx context.Context, p authz.Principal, workspace, id, requestID string, timeoutMs int64) (contracts.AndroidNetworkCapture, error) {
	return s.mutate(ctx, p, workspace, id, requestID, "stop", timeoutMs, false)
}

func (s *AndroidCaptureService) mutate(ctx context.Context, p authz.Principal, workspace, id, requestID, kind string, timeout int64, cleanup bool) (contracts.AndroidNetworkCapture, error) {
	if !cleanup {
		if err := captureAuthorize(p, workspace, "network.manual"); err != nil {
			return contracts.AndroidNetworkCapture{}, err
		}
	}
	if timeout < 0 {
		return contracts.AndroidNetworkCapture{}, errors.New("ANDROID_CAPTURE_STOP_TIMEOUT_INVALID")
	}
	hash := captureHash([]any{id, kind, timeout})
	s.n.mu.Lock()
	r, rev, err := s.record(ctx, workspace, id)
	if err == nil && !cleanup && (r.Ownership.Kind != "manual" || r.Capture.PrincipalID != p.ID) {
		err = errors.New("ANDROID_CAPTURE_PRINCIPAL_MISMATCH")
	}
	if err != nil {
		s.n.mu.Unlock()
		return r.Capture, err
	}
	if r.SourceRetirement != nil {
		s.n.mu.Unlock()
		return r.Capture, errors.New("NETWORK_CAPTURE_SOURCE_RETIREMENT_ADMISSION_CLOSED")
	}
	prior, exists, err := s.request(ctx, r.Capture.PrincipalID, workspace, requestID, kind, hash)
	if err != nil || exists {
		s.n.mu.Unlock()
		if err == nil && (kind == "start" || kind == "stop") {
			return s.waitStatus(ctx, workspace, id, requestID)
		}
		return prior.Capture, err
	}
	// Stop is selected once, including its relative native budget. A new
	// caller ID cannot turn an unresolved Stop into another native dispatch.
	if r.Capture.StopIntent.RequestID != "" {
		s.n.mu.Unlock()
		return r.Capture, errors.New("ANDROID_CAPTURE_STOP_ALREADY_ADMITTED")
	}
	// Consent finishes only after the real Activity result and onDestroy.
	// Its owner may independently cancel that exact capture using Stop.
	cancelConsent := kind == "stop" && r.Pending && r.LastKind == "consent" && r.Plan.PlanHash != ""
	if r.Pending && !cancelConsent || r.Plan.PlanHash == "" || r.Capture.State == "closed" || kind != "stop" && r.Capture.EngineInstance != s.config.EngineInstance {
		s.n.mu.Unlock()
		return r.Capture, errors.New("ANDROID_CAPTURE_RECONCILIATION_REQUIRED")
	}
	if kind == "start" && r.Capture.State != "prepared" || kind == "consent" && r.Capture.State != "consent_required" && r.Capture.State != "consent_denied" {
		s.n.mu.Unlock()
		return r.Capture, errors.New("ANDROID_CAPTURE_STATE_INVALID")
	}
	guards, err := s.operationGuardsLocked(ctx, r, kind == "stop")
	if err != nil {
		s.n.mu.Unlock()
		return r.Capture, err
	}
	carrier, carrierErr := s.n.captureControlDevice(ctx, r.Device)
	if carrierErr != nil {
		s.n.mu.Unlock()
		return r.Capture, carrierErr
	}
	r.LastRequestID, r.LastKind, r.Pending = requestID, kind, true
	r.Capture.UpdatedAt, r.Capture.ErrorCode = store.Now(), ""
	if kind == "stop" {
		r.Capture.State = "stopping"
		r.Capture.StopIntent = contracts.AndroidCaptureStopIntent{RequestID: requestID, TimeoutMs: timeout}
	} else if kind == "start" {
		r.Capture.State = "starting"
	}
	err = s.n.DB.Batch(ctx, append(guards, store.Doc{Kind: "android_capture", ID: id, Workspace: workspace, Value: r, Expected: &rev}, captureRequestDoc(r, requestID, kind, hash)), "network.android_capture_"+kind+"_intent", id, captureEvent(r))
	s.n.mu.Unlock()
	if err != nil {
		return r.Capture, err
	}
	q := contracts.NativeNetworkCaptureMutationRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: requestID, PlanHash: r.Plan.PlanHash}
	var result contracts.NativeNetworkCaptureResult
	if kind == "stop" {
		result, err = s.config.Adapter.NetworkCaptureStop(ctx, carrier, r.Plan, contracts.NativeNetworkCaptureStopRequest{ProtocolVersion: q.ProtocolVersion, Owner: q.Owner, RequestID: requestID, PlanHash: q.PlanHash, TimeoutMs: timeout})
	} else if kind == "start" {
		result, err = s.config.Adapter.NetworkCaptureStart(ctx, carrier, r.Plan, q)
	} else {
		result, err = s.config.Adapter.NetworkCaptureConsent(ctx, carrier, r.Plan, q)
	}
	c, err := s.receive(ctx, r, rev+1, result, err)
	if err == nil && (kind == "start" && c.State == "starting" || kind == "stop" && c.State == "stopping") {
		// The immutable admission and its first receipt are durable before
		// waiting. Status follows that request; it cannot dispatch it again.
		return s.waitStatus(ctx, workspace, id, requestID)
	}
	return c, err
}

// Receipt persistence has its own short durability deadline, not a native task
// timeout. Cancellation cannot erase the already committed operation intent.
func capturePersistence(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}
