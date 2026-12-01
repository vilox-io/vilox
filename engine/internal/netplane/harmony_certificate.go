package netplane

import (
	"context"
	"encoding/base64"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/store"
)

type harmonyCertificateAdapter interface {
	CertificateMaterial(context.Context, contracts.Device, contracts.NativeHarmonyCertificateMaterialRequest) (contracts.NativeHarmonyCertificateResult, error)
	CertificateRead(context.Context, contracts.Device, contracts.NativeHarmonyCertificateReadRequest, bool) (contracts.NativeHarmonyCertificateResult, error)
}

// This record admits one material dispatch independently of the VPN journal.
// An absent reply is reconciled only by reading this original operation.
type harmonyCertificateRecord struct {
	Device       contracts.Device                     `json:"device"`
	Request      contracts.HarmonyCertificateMaterial `json:"request"`
	CaptureID    string                               `json:"captureId"`
	BindingID    string                               `json:"bindingId"`
	ScopeHash    string                               `json:"scopeHash"`
	DispatchedAt string                               `json:"dispatchedAt"`
}

func harmonyCertificateID(s Session) string {
	if isExplicitProxyCapture(s) {
		return s.SessionID + ":" + s.RouteID
	}
	if isHostRouteCapture(s) {
		return s.SessionID + ":" + s.Capture.Facts.HostRouteAttachmentID
	}
	if isHostCapture(s) {
		return s.SessionID + ":" + s.Capture.Facts.HostCaptureID
	}
	return s.SessionID + ":" + s.Capture.Facts.NativeCaptureID
}

// Host capture and the Agent's certificate control are separate. An owned
// HTTPS relay can use the current Harmony Agent to check trust on either kind
// of device. The capture adapter still validates the supported source.
func (n *Netplane) harmonyCertificatePreparation(ctx context.Context, workspace string, device contracts.Device) (contracts.PreparationRecord, []store.Doc, error) {
	if device.Platform != "harmony" || device.PreparationID == "" || device.Fenced {
		return contracts.PreparationRecord{}, nil, errors.New("CURRENT_PREPARATION_REQUIRED")
	}
	source, guards, err := n.captureNativeSource(ctx, workspace, device)
	if errors.Is(err, store.ErrNotFound) {
		return source, nil, errors.New("CURRENT_PREPARATION_REQUIRED")
	}
	if err != nil {
		return source, nil, err
	}
	process, err := captureNativeProcess(source)
	if err != nil {
		return source, nil, err
	}
	if source.State != "completed" || process.Status == "closed" {
		return source, nil, errors.New("CURRENT_PREPARATION_REQUIRED")
	}
	return source, guards, nil
}

// Certificate ownership follows the selected capture and its prepared control
// carrier. A VM's Mac capture does not imply that it can start a native VPN.
func (n *Netplane) harmonyCertificateOwner(ctx context.Context, s Session) (device contracts.Device, captureID, preparationID string, guards []store.Doc, err error) {
	if isExplicitProxyCapture(s) {
		if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
			return
		}
		if device.Kind != "simulator" {
			return device, "", "", nil, errors.New("CURRENT_PREPARATION_REQUIRED")
		}
		source, preparationGuards, readErr := n.harmonyCertificatePreparation(ctx, s.WorkspaceID, device)
		if readErr != nil {
			return device, "", "", nil, readErr
		}
		n.mu.Lock()
		routeGuards, readErr := n.explicitProxyGuardsLocked(ctx, s)
		n.mu.Unlock()
		if readErr != nil {
			return device, "", "", nil, readErr
		}
		return device, s.RouteID, source.PreparationID, append(preparationGuards, routeGuards...), nil
	}
	if isHostRouteCapture(s) {
		if s.Capture.Facts.HostRouteTransport != "https" || n.HostRoutes == nil {
			err = errors.New("HOST_ROUTE_CAPTURE_TRANSPORT_UNCONFIRMED")
			return
		}
		var route hostRouteCapture
		var revision int64
		route, revision, err = n.hostRouteRecord(ctx, s)
		if err != nil {
			return
		}
		if _, err = n.DB.Get(ctx, "device", s.DeviceID, &device); err != nil {
			return
		}
		selected, err := n.HostRoutes.SelectCapture(ctx, s.WorkspaceID, route.Selection.Route.RouteID, device)
		if err != nil {
			return device, "", "", nil, err
		}
		if selected.OwnerHash != route.Selection.OwnerHash {
			return device, "", "", nil, errors.New("HOST_ROUTE_CAPTURE_OWNER_CHANGED")
		}
		source, guards, err := n.harmonyCertificatePreparation(ctx, s.WorkspaceID, device)
		if err != nil {
			return device, "", "", nil, err
		}
		guards = append(guards, n.HostRoutes.CaptureGuards(selected)...)
		guards = append(guards, store.Doc{Kind: "host_route_capture", ID: route.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true})
		return device, route.ID, source.PreparationID, guards, nil
	}
	if isHostCapture(s) {
		var capture hostCaptureRecord
		var revision int64
		capture, revision, err = n.hostCaptureRecord(ctx, s)
		if err != nil {
			return
		}
		_, err = n.DB.Get(ctx, "device", s.DeviceID, &device)
		if err != nil {
			return
		}
		if device.Kind != "simulator" {
			return device, "", "", nil, errors.New("CURRENT_PREPARATION_REQUIRED")
		}
		if err = n.validateHostCaptureTarget(ctx, device, s.Capture.Scope, capture.Configuration, boundConnectionGeneration(s)); err != nil {
			return
		}
		var source contracts.PreparationRecord
		source, guards, err = n.harmonyCertificatePreparation(ctx, s.WorkspaceID, device)
		if err != nil {
			return
		}
		guards = append(guards, store.Doc{Kind: "host_capture", ID: capture.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true})
		return device, capture.ID, source.PreparationID, guards, nil
	}
	var capture harmonyCaptureRecord
	var revision int64
	capture, revision, err = n.HarmonyCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
	if err != nil {
		return
	}
	return capture.Device, capture.Plan.Owner.CaptureID, capture.Plan.Owner.PreparationID,
		[]store.Doc{{Kind: "harmony_capture", ID: capture.Plan.Owner.CaptureID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true}}, nil
}

func (n *Netplane) certificateAdapter() (harmonyCertificateAdapter, error) {
	if n.HarmonyCapture == nil {
		return nil, errors.New("HARMONY_CAPTURE_UNAVAILABLE")
	}
	adapter, ok := n.HarmonyCapture.config.Adapter.(harmonyCertificateAdapter)
	if !ok {
		return nil, errors.New("HARMONY_CERTIFICATE_TRANSPORT_UNAVAILABLE")
	}
	return adapter, nil
}

// The Vilox CA is material wherever HarmonyOS must accept the Engine's TLS
// leaf: the Agent VPN, an owned HTTPS host route, or the macOS transparent
// capture a simulator uses for its app scope. A Harmony VM cannot start the
// Agent VPN, so its apps scope is that host capture.
func harmonyCaptureRequiresCA(s Session, device contracts.Device) bool {
	if device.Platform != "harmony" {
		return false
	}
	if isExplicitProxyCapture(s) {
		return true
	}
	if isHostRouteCapture(s) {
		return s.Capture.Facts.HostRouteTransport == "https"
	}
	if isHostCapture(s) {
		return device.Kind == "simulator"
	}
	return s.Capture.Scope.Requested.Kind == "apps"
}

func (n *Netplane) prepareHarmonyCertificate(ctx context.Context, s Session) error {
	material, err := n.captureMaterials(ctx, s)
	if err != nil {
		return err
	}
	adapter, err := n.certificateAdapter()
	if err != nil {
		return err
	}
	device, captureID, preparationID, guards, err := n.harmonyCertificateOwner(ctx, s)
	if err != nil {
		return err
	}
	r := harmonyCertificateRecord{Device: device, Request: contracts.HarmonyCertificateMaterial{
		OperationID: store.ID("certificate"), DeviceID: s.DeviceID, PreparationID: preparationID,
		NetworkSessionID: s.SessionID, CaDer: material.CaDer, CaSha256: material.Sha256["ca.cer"]},
		CaptureID: captureID, BindingID: s.BindingID, ScopeHash: s.Capture.ScopeHash, DispatchedAt: store.Now()}
	// A prepare that still holds this Session's own material re-sends that
	// identical operation; receive is idempotent for it, so a lost reply or a
	// restarted Agent is repaired by resending rather than by trusting an old
	// answer. Anything else is a new operation that replaces the admission.
	var prior harmonyCertificateRecord
	priorRevision, readErr := n.DB.GetInWorkspace(ctx, "harmony_certificate", harmonyCertificateID(s), s.WorkspaceID, &prior)
	if readErr != nil && !errors.Is(readErr, store.ErrNotFound) {
		return readErr
	}
	if readErr == nil && sameHarmonyCertificateDispatch(prior, r) {
		r = prior
		r.Device, r.BindingID, r.DispatchedAt = device, s.BindingID, store.Now()
	}
	certificate := store.Doc{Kind: "harmony_certificate", ID: harmonyCertificateID(s), Workspace: s.WorkspaceID, Value: r}
	if readErr != nil {
		certificate.CreateOnly = true
	} else {
		certificate.Expected = &priorRevision
	}
	d, err := n.captureControlDevice(ctx, r.Device)
	if err != nil {
		return err
	}
	// Session/CA selection and the dispatch admission are one CAS boundary.
	n.mu.Lock()
	var current Session
	rev, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
	if err == nil && (!sameSession(current, s) || !listenerLive(n.listeners[s.SessionID])) {
		err = store.ErrConflict
	}
	if err == nil {
		docs := append(guards, []store.Doc{
			captureDeviceGuard(d),
			{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Expected: &rev, ReadOnly: true},
			certificate,
		}...)
		err = n.DB.Batch(ctx, docs, "network.harmony_certificate_dispatched", s.SessionID, map[string]string{"operationId": r.Request.OperationID, "caSha256": r.Request.CaSha256})
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	response, err := adapter.CertificateMaterial(ctx, d, contracts.NativeHarmonyCertificateMaterialRequest{
		ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: d.DeviceID, PreparationID: r.Request.PreparationID, SessionID: d.SessionID, CaMaterial: r.Request})
	if err != nil {
		return err
	}
	return validateHarmonyCertificate(r, response.CaMaterial)
}

// The re-send only owns the exact original operation: same capture, prepared
// control source, session and CA material.
func sameHarmonyCertificateDispatch(prior, next harmonyCertificateRecord) bool {
	return prior.Request.OperationID != "" &&
		prior.Device.DeviceID == next.Device.DeviceID &&
		prior.CaptureID == next.CaptureID &&
		prior.ScopeHash == next.ScopeHash &&
		prior.Request.PreparationID == next.Request.PreparationID &&
		prior.Request.NetworkSessionID == next.Request.NetworkSessionID &&
		prior.Request.DeviceID == next.Request.DeviceID &&
		prior.Request.CaDer == next.Request.CaDer &&
		prior.Request.CaSha256 == next.Request.CaSha256
}

func validateHarmonyCertificate(r harmonyCertificateRecord, result contracts.HarmonyCertificateOperation) error {
	if contracts.Validate("HarmonyCertificateOperation", result) != nil || result.OperationID != r.Request.OperationID || result.Record.Request != r.Request {
		return errors.New("HARMONY_CERTIFICATE_OPERATION_CHANGED")
	}
	observations := []contracts.HarmonyCertificateTrust{result.Record.Trust}
	if result.Record.LastCompleteTrust != nil {
		observations = append(observations, *result.Record.LastCompleteTrust)
	}
	for _, observation := range observations {
		for _, match := range observation.Matches {
			der, err := base64.StdEncoding.Strict().DecodeString(match.SystemCaDer)
			if err != nil || base64.StdEncoding.EncodeToString(der) != match.SystemCaDer || match.DerSha256 != r.Request.CaSha256 || match.FingerprintSha256 != r.Request.CaSha256 || digest.Hash(der) != r.Request.CaSha256 || match.SystemCaDer != r.Request.CaDer {
				return errors.New("HARMONY_CERTIFICATE_STORE_IDENTITY_CHANGED")
			}
		}
	}
	return nil
}
func (n *Netplane) harmonyCertificateFacts(ctx context.Context, s Session, material contracts.NetworkCaptureMaterials) (*contracts.HarmonyCertificateOperation, error) {
	var r harmonyCertificateRecord
	if _, err := n.DB.GetInWorkspace(ctx, "harmony_certificate", harmonyCertificateID(s), s.WorkspaceID, &r); err != nil {
		return nil, err
	}
	_, captureID, preparationID, _, err := n.harmonyCertificateOwner(ctx, s)
	if err != nil {
		return nil, err
	}
	if r.CaptureID != captureID || r.Request.PreparationID != preparationID || r.Request.NetworkSessionID != s.SessionID || r.Request.DeviceID != s.DeviceID || r.ScopeHash != s.Capture.ScopeHash || r.Request.CaDer != material.CaDer || r.Request.CaSha256 != material.Sha256["ca.cer"] || r.DispatchedAt == "" {
		return nil, errors.New("HARMONY_CERTIFICATE_SESSION_CHANGED")
	}
	d, err := n.captureControlDevice(ctx, r.Device)
	if err != nil {
		return nil, err
	}
	adapter, err := n.certificateAdapter()
	if err != nil {
		return nil, err
	}
	response, err := adapter.CertificateRead(ctx, d, contracts.NativeHarmonyCertificateReadRequest{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: d.DeviceID, PreparationID: r.Request.PreparationID, SessionID: d.SessionID, OperationID: r.Request.OperationID}, true)
	if err != nil {
		return nil, err
	}
	if err = validateHarmonyCertificate(r, response.CaMaterial); err != nil {
		return nil, err
	}
	return &response.CaMaterial, nil
}
