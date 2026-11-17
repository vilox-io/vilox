package netplane

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

func (n *Netplane) captureAdmissionLocked(ctx context.Context, session Session) ([]store.Doc, error) {
	if isExplicitProxyCapture(session) {
		return n.explicitProxyGuardsLocked(ctx, session)
	}
	if isHostCapture(session) {
		return n.hostCaptureAdmissionLocked(ctx, session)
	}
	if isHostRouteCapture(session) {
		return n.hostRouteProofLocked(ctx, session)
	}
	if isIOSPacketCapture(session) {
		return n.iosPacketCaptureAdmissionLocked(ctx, session)
	}
	var d contracts.Device
	if _, err := n.DB.Get(ctx, "device", session.DeviceID, &d); err != nil {
		return nil, err
	}
	if d.Platform == "ios" && d.Kind == "physical" {
		return n.iosPacketCaptureAdmissionLocked(ctx, session)
	}
	if d.Platform != "harmony" {
		return n.androidCaptureAdmissionLocked(ctx, session)
	}
	var o harmonyCaptureOwner
	r, err := n.DB.Get(ctx, "harmony_capture_owner", d.DeviceID, &o)
	docs := []store.Doc{}
	if errors.Is(err, store.ErrNotFound) {
		docs = append(docs, store.Doc{Kind: "harmony_capture_owner", ID: d.DeviceID, CreateOnly: true, Value: harmonyCaptureOwner{DeviceID: d.DeviceID}})
	} else if err != nil {
		return nil, err
	} else {
		if o.DeviceID != d.DeviceID || o.CaptureID != "" || o.WorkspaceID != "" {
			return nil, errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
		}
		docs = append(docs, store.Doc{Kind: "harmony_capture_owner", ID: d.DeviceID, Expected: &r, ReadOnly: true})
	}
	proof, err := n.captureProofLocked(ctx, session)
	return append(docs, proof...), err
}

func (n *Netplane) captureProofLocked(ctx context.Context, s Session) ([]store.Doc, error) {
	if isExplicitProxyCapture(s) {
		return nil, nil
	} // Ordinary route/endpoint closure owns these sockets.
	if isHostCapture(s) {
		return n.hostCaptureProofLocked(ctx, s)
	}
	if isHostRouteCapture(s) {
		return n.hostRouteProofLocked(ctx, s)
	}
	if isIOSPacketCapture(s) {
		return n.iosPacketCaptureProofLocked(ctx, s)
	}
	if s.Capture.Facts.Platform != "harmony" {
		return n.androidCaptureProofLocked(ctx, s)
	}
	if s.Capture.Facts.NativeCaptureID == "" {
		return nil, nil
	}
	if n.HarmonyCapture == nil {
		return nil, errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
	}
	r, revision, err := n.HarmonyCapture.record(ctx, s.WorkspaceID, s.Capture.Facts.NativeCaptureID)
	if err != nil {
		return nil, err
	}
	var closure contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", harmonyCaptureResource(r).ResourceID, s.WorkspaceID, &closure)
	want := harmonyCaptureResource(r)
	if err != nil || r.Plan.Owner.NetworkSessionID != s.SessionID || r.Device.DeviceID != s.DeviceID || !r.Closed || r.ProofRef == "" || closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || closure.Status != "closed" || closure.ProofRef != r.ProofRef {
		return nil, errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
	}
	return []store.Doc{{Kind: "harmony_capture", ID: r.Plan.Owner.CaptureID, Workspace: s.WorkspaceID, Expected: &revision, ReadOnly: true}, {Kind: "closure", ID: closure.ResourceID, Workspace: s.WorkspaceID, Expected: &cr, ReadOnly: true}}, nil
}
