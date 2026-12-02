package netplane

import (
	"context"
	"encoding/base64"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type harmonyCertificateAdapter interface {
	CertificateMaterial(context.Context, contracts.Device, contracts.NativeHarmonyCertificateMaterialRequest) (contracts.NativeHarmonyCertificateResult, error)
	CertificateRead(context.Context, contracts.Device, contracts.NativeHarmonyCertificateReadRequest, bool) (contracts.NativeHarmonyCertificateResult, error)
}

// This record admits one material dispatch independently of the capture journal.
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
	return s.SessionID + ":" + s.Capture.Facts.HostRouteAttachmentID
}

// configurationPreparationId is written by the native configure step and
// retained by wireless Claim. Dependencies identify the immediate carrier
// predecessor; they are not a second way to guess the bootstrap source.
func captureConfigurationSource(preparation contracts.PreparationRecord) (string, error) {
	source := providers.BindingString(preparation, "configurationPreparationId")
	if source == "" || preparation.PreparationID == "" {
		return "", errors.New("NETWORK_CAPTURE_CONFIGURATION_SOURCE_REQUIRED")
	}
	if preparation.Kind == "wireless" {
		if len(preparation.Dependencies) != 1 || preparation.Dependencies[0] != providers.Parameter(preparation, "sourcePreparationId") {
			return "", errors.New("NETWORK_CAPTURE_CONFIGURATION_SOURCE_CHANGED")
		}
	} else if source != preparation.PreparationID {
		return "", errors.New("NETWORK_CAPTURE_CONFIGURATION_SOURCE_CHANGED")
	}
	return source, nil
}

func captureNativeProcess(preparation contracts.PreparationRecord) (contracts.ResourceClosure, error) {
	kind := preparation.BaseDevice.Platform + "_native_process"
	var source contracts.ResourceClosure
	for _, resource := range preparation.Resources {
		if resource.Kind != kind {
			continue
		}
		if source.ResourceID != "" || resource.OwnerScope != "studio" {
			return source, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_RESOURCE_CHANGED")
		}
		source = resource
	}
	if source.ResourceID == "" {
		return source, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_RESOURCE_REQUIRED")
	}
	return source, nil
}

// Harmony certificate control uses the retained native source, not a new
// carrier selection.
func (n *Netplane) harmonyCertificatePreparation(ctx context.Context, workspace string, device contracts.Device) (contracts.PreparationRecord, []store.Doc, error) {
	if device.Platform != "harmony" || device.PreparationID == "" {
		return contracts.PreparationRecord{}, nil, errors.New("CURRENT_PREPARATION_REQUIRED")
	}
	var carrier contracts.PreparationRecord
	carrierRevision, err := n.DB.GetInWorkspace(ctx, "preparation", device.PreparationID, workspace, &carrier)
	if errors.Is(err, store.ErrNotFound) {
		return carrier, nil, errors.New("CURRENT_PREPARATION_REQUIRED")
	}
	if err != nil {
		return carrier, nil, err
	}
	if carrier.State != "completed" {
		return carrier, nil, errors.New("CURRENT_PREPARATION_REQUIRED")
	}
	if carrier.PreparationID != device.PreparationID || carrier.DeviceID != device.DeviceID || carrier.WorkspaceID != workspace ||
		carrier.BaseDevice.Platform != device.Platform || carrier.BaseDevice.Kind != device.Kind || carrier.BaseDevice.PlatformIdentityRef != device.PlatformIdentityRef ||
		carrier.CandidateDevice.BootIdentity == "" || carrier.CandidateDevice.BootIdentity != device.BootIdentity {
		return carrier, nil, errors.New("NETWORK_CAPTURE_CARRIER_PREPARATION_CHANGED")
	}
	configurationID, err := captureConfigurationSource(carrier)
	if err != nil {
		return carrier, nil, err
	}
	guards := []store.Doc{{Kind: "preparation", ID: carrier.PreparationID, Workspace: workspace, Expected: &carrierRevision, ReadOnly: true}}
	source := carrier
	if configurationID != carrier.PreparationID {
		var sourceRevision int64
		sourceRevision, err = n.DB.GetInWorkspace(ctx, "preparation", configurationID, workspace, &source)
		if err != nil {
			return source, nil, err
		}
		guards = append(guards, store.Doc{Kind: "preparation", ID: configurationID, Workspace: workspace, Expected: &sourceRevision, ReadOnly: true})
	}
	configured, err := captureConfigurationSource(source)
	if err != nil || configured != configurationID || source.PreparationID != configurationID || source.Kind == "wireless" || source.DeviceID != device.DeviceID || source.WorkspaceID != workspace ||
		source.BaseDevice.Platform != device.Platform || source.BaseDevice.Kind != device.Kind || source.BaseDevice.PlatformIdentityRef != device.PlatformIdentityRef ||
		source.CandidateDevice.BootIdentity != device.BootIdentity {
		return source, nil, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_PREPARATION_CHANGED")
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
		source, guards, err := n.harmonyCertificatePreparation(ctx, s.WorkspaceID, device)
		if err != nil {
			return device, "", "", nil, err
		}
		guards = append(guards, n.HostRoutes.CaptureGuards(selected)...)
		guards = append(guards, store.Doc{Kind: "host_route_capture", ID: route.ID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true})
		return device, route.ID, source.PreparationID, guards, nil
	}
	return device, "", "", nil, errors.New("CURRENT_PREPARATION_REQUIRED")
}

func (n *Netplane) certificateAdapter() (harmonyCertificateAdapter, error) {
	if n.HarmonyCertificates == nil {
		return nil, errors.New("HARMONY_CERTIFICATE_TRANSPORT_UNAVAILABLE")
	}
	return n.HarmonyCertificates, nil
}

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
	return false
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
	d := r.Device
	// Session/CA selection and the dispatch admission are one CAS boundary.
	n.mu.Lock()
	var current Session
	rev, err := n.DB.GetInWorkspace(ctx, "network_session", s.SessionID, s.WorkspaceID, &current)
	if err == nil && (!sameSession(current, s) || !listenerLive(n.listeners[s.SessionID])) {
		err = store.ErrConflict
	}
	if err == nil {
		docs := append(guards, []store.Doc{
			store.DeviceBindingGuard(d),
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
	d := r.Device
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
