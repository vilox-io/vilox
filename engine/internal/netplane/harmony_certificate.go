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
	return s.SessionID + ":" + s.Capture.Facts.NativeCaptureID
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
func (n *Netplane) prepareHarmonyCertificate(ctx context.Context, s Session) error {
	material, err := n.nativeAppCaptureMaterials(ctx, s)
	if err != nil {
		return err
	}
	adapter, err := n.certificateAdapter()
	if err != nil {
		return err
	}
	capture, _, err := n.HarmonyCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
	if err != nil {
		return err
	}
	var old harmonyCertificateRecord
	if _, err = n.DB.GetInWorkspace(ctx, "harmony_certificate", harmonyCertificateID(s), s.WorkspaceID, &old); err == nil {
		// Existing admission is never another material send, even after a lost reply.
		_, err = n.harmonyCertificateFacts(ctx, s, material)
		return err
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	r := harmonyCertificateRecord{Device: capture.Device, Request: contracts.HarmonyCertificateMaterial{
		OperationID: store.ID("certificate"), DeviceID: s.DeviceID, PreparationID: capture.Plan.Owner.PreparationID,
		NetworkSessionID: s.SessionID, CaDer: material.CaDer, CaSha256: material.Sha256["ca.cer"]},
		CaptureID: capture.Plan.Owner.CaptureID, BindingID: s.BindingID, ScopeHash: s.Capture.ScopeHash, DispatchedAt: store.Now()}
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
		err = n.DB.Batch(ctx, []store.Doc{
			captureDeviceGuard(d),
			{Kind: "network_session", ID: s.SessionID, Workspace: s.WorkspaceID, Expected: &rev, ReadOnly: true},
			{Kind: "harmony_certificate", ID: harmonyCertificateID(s), Workspace: s.WorkspaceID, Value: r, CreateOnly: true},
		}, "network.harmony_certificate_dispatched", s.SessionID, map[string]string{"operationId": r.Request.OperationID, "caSha256": r.Request.CaSha256})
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
	if r.CaptureID != s.Capture.Facts.NativeCaptureID || r.Request.NetworkSessionID != s.SessionID || r.Request.DeviceID != s.DeviceID || r.ScopeHash != s.Capture.ScopeHash || r.Request.CaDer != material.CaDer || r.Request.CaSha256 != material.Sha256["ca.cer"] || r.DispatchedAt == "" {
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
