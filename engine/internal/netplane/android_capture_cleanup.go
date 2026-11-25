package netplane

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
)

// Startup inventories retained owners and their local closure obligations.
// Original native status and finite journal import belong to explicit reads or
// cleanup; historical source IO must not gate unrelated Engine readiness.
func (s *AndroidCaptureService) RecoverReadOnly(ctx context.Context) ([]contracts.AndroidNetworkCapture, error) {
	rows, err := s.n.DB.List(ctx, "android_capture_owner", "")
	if err != nil {
		return nil, err
	}
	out := []contracts.AndroidNetworkCapture{}
	for _, raw := range rows {
		var owner androidCaptureOwner
		if err := contracts.DecodeJSON(raw, &owner); err != nil {
			return out, err
		}
		if owner.CaptureID == "" {
			continue
		}
		r, _, err := s.record(ctx, owner.WorkspaceID, owner.CaptureID)
		if err != nil {
			return out, err
		}
		if r.Capture.Owner.DeviceID != owner.DeviceID {
			return out, errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED")
		}
		var resource contracts.ResourceClosure
		if _, err := s.n.DB.GetInWorkspace(ctx, "closure", r.Capture.ResourceID, owner.WorkspaceID, &resource); err != nil {
			return out, err
		}
		if err := contracts.Validate("ResourceClosure", resource); err != nil {
			return out, err
		}
		want := captureResource(r)
		if resource.ResourceID != want.ResourceID || resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata) {
			return out, errors.New("ANDROID_CAPTURE_CLOSURE_OWNER_CHANGED")
		}
		if (r.Capture.State == "closed") != (resource.Status == "closed") || r.Capture.State == "closed" && (r.Capture.ProofRef == "" || resource.ProofRef != r.Capture.ProofRef) {
			return out, errors.New("ANDROID_CAPTURE_CLOSURE_STATE_MISMATCH")
		}
		out = append(out, r.Capture)
	}
	return out, nil
}

// Close's first native Stop uses the caller's explicit remaining budget. No
// deadline means zero native admission wait, not an invented task timeout.
// Settlement observes that original request with the caller's cancellation;
// subsequent closes can never retransmit it.
func (n *Netplane) closeAndroidCapture(ctx context.Context, workspace, sessionID string, shutdown bool) error {
	n.mu.Lock()
	var session Session
	rev, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
	if err != nil || session.Capture.Facts.Platform != "android" || session.Capture.Facts.NativeCaptureID == "" {
		n.mu.Unlock()
		return err
	}
	if !shutdown && session.Owner.RunID != "" {
		n.mu.Unlock()
		return errors.New("SESSION_BORROWED")
	}
	if n.AndroidCapture == nil {
		n.mu.Unlock()
		return errors.New("ANDROID_CAPTURE_CLEANUP_REQUIRED")
	}
	s := n.AndroidCapture
	r, _, err := s.record(ctx, workspace, session.Capture.Facts.NativeCaptureID)
	if err == nil && (r.Capture.SessionID != sessionID || r.Capture.Owner.DeviceID != session.DeviceID) {
		err = errors.New("ANDROID_CAPTURE_SESSION_OWNER_CHANGED")
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	if r.Capture.State == "closed" {
		_, err := n.androidCaptureProofLocked(ctx, session)
		n.mu.Unlock()
		return err
	}
	// This fence also excludes a new Prepare after Stop closes the old owner
	// but before ordinary listener teardown takes n.mu again.
	if session.State != "unresolved" {
		session.State = "unresolved"
		err = n.DB.Batch(ctx, []store.Doc{{Kind: "network_session", ID: sessionID, Workspace: workspace, Value: session, Expected: &rev}}, "network.android_capture_session_closing", sessionID, map[string]any{"captureId": r.Capture.CaptureID})
		if err == nil && n.listeners[sessionID] != nil {
			n.listeners[sessionID].session = session
		}
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	return s.closeCapture(ctx, r)
}

// Both owners retire the same native operation and journal. The caller fences
// its own session/endpoint before entry, and must keep its route/listener live
// until this exact resource proof has committed.
func (s *AndroidCaptureService) closeCapture(ctx context.Context, r androidCaptureRecord) error {
	if androidSourceRetirementComplete(r) {
		return s.attemptClosedProof(ctx, r)
	}
	if closed, err := s.closeBootRetiredCapture(ctx, r); closed || err != nil {
		return err
	}
	if closed, err := s.closeAfterCaptureProcessExit(ctx, r); closed || err != nil {
		return err
	}
	workspace := r.Capture.WorkspaceID
	if r.Capture.StopIntent.RequestID != "" {
		c, err := s.waitStatus(ctx, workspace, r.Capture.CaptureID, r.Capture.StopIntent.RequestID)
		if err != nil {
			return err
		}
		if c.State != "closed" || c.ProofRef == "" {
			return errors.New("ANDROID_CAPTURE_STOP_UNCONFIRMED")
		}
		return nil
	}
	if (r.Pending && r.LastKind != "consent") || r.Plan.PlanHash == "" {
		c, err := s.waitStatus(ctx, workspace, r.Capture.CaptureID, r.LastRequestID)
		if err != nil {
			return err
		}
		if c.State == "unresolved" {
			return errors.New("ANDROID_CAPTURE_RECONCILIATION_REQUIRED")
		}
	}
	budget := int64(0)
	if deadline, ok := ctx.Deadline(); ok {
		budget = max(0, time.Until(deadline).Milliseconds())
	}
	c, err := s.mutate(ctx, authz.Principal{}, workspace, r.Capture.CaptureID, store.ID("capture_close"), "stop", budget, true)
	if err != nil {
		return err
	}
	if c.State != "closed" || c.ProofRef == "" {
		return errors.New("ANDROID_CAPTURE_STOP_UNCONFIRMED")
	}
	return nil
}

// This separate source fact does not fabricate a successful native Stop or a
// final journal. The old capture generation cannot survive its observed boot.
func (s *AndroidCaptureService) closeBootRetiredCapture(ctx context.Context, expected androidCaptureRecord) (bool, error) {
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	r, revision, err := s.record(ctx, expected.Capture.WorkspaceID, expected.Capture.CaptureID)
	if err != nil {
		return false, err
	}
	if captureHash(r) != captureHash(expected) {
		return false, store.ErrConflict
	}
	proof, guards, found, err := s.n.captureBootRetirement(ctx, r)
	if err != nil || !found {
		return false, err
	}
	var owner androidCaptureOwner
	or, err := s.n.DB.Get(ctx, "android_capture_owner", r.Device.DeviceID, &owner)
	if err != nil || owner.DeviceID != r.Device.DeviceID || owner.WorkspaceID != r.Capture.WorkspaceID || owner.CaptureID != r.Capture.CaptureID {
		return false, errors.Join(errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED"), err)
	}
	var resource contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(ctx, "closure", r.Capture.ResourceID, r.Capture.WorkspaceID, &resource)
	want := captureResource(r)
	if err != nil || resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata) || resource.Status == "closed" {
		return false, errors.Join(errors.New("ANDROID_CAPTURE_CLOSURE_OWNER_CHANGED"), err)
	}
	r.Capture.State, r.Pending, r.Capture.UpdatedAt = "closed", false, store.Now()
	r.Capture.ProofRef = proof.ProofRef + ":capture:" + r.Plan.Owner.CaptureID + ":" + r.Plan.Owner.Generation
	resource.Status, resource.ProofRef = "closed", r.Capture.ProofRef
	resource.Reason = "original kernel generation ended; original native result and journal cursor are unchanged"
	owner.CaptureID, owner.WorkspaceID = "", ""
	docs := append(guards,
		store.Doc{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: r.Capture.WorkspaceID, Value: r, Expected: &revision},
		store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: r.Capture.WorkspaceID, Value: resource, Expected: &cr},
		store.Doc{Kind: "android_capture_owner", ID: owner.DeviceID, Value: owner, Expected: &or},
	)
	gap := captureGap(r, "native_journal_unavailable_after_boot")
	gap["proofRef"], gap["oldBoot"], gap["observedBoot"] = proof.ProofRef, proof.Device.BootIdentity, proof.Observation.After
	err = s.n.DB.Batch(ctx, docs, "network.capture_gap", r.Capture.BindingID, gap)
	return err == nil, err
}

func (n *Netplane) captureBootRetirement(ctx context.Context, r androidCaptureRecord) (lifecycle.BootRetirement, []store.Doc, bool, error) {
	var proof lifecycle.BootRetirement
	if r.Ownership.Kind != "attempt" {
		return proof, nil, false, nil
	}
	id := lifecycle.BootRetirementID(r.Device)
	pr, err := n.DB.GetInWorkspace(ctx, "kernel_boot_retirement", id, r.Capture.WorkspaceID, &proof)
	if errors.Is(err, store.ErrNotFound) {
		return proof, nil, false, nil
	}
	if err != nil {
		return proof, nil, false, err
	}
	if !proof.Matches(r.Device, r.Capture.WorkspaceID, r.Ownership.RunID, r.Ownership.Client.ClientGeneration) || r.Plan.Owner.CaptureID != r.Capture.CaptureID || r.Plan.Owner.Generation == "" || r.Plan.Owner.PreparationID == "" || r.Plan.Owner.NetworkSessionID != r.Capture.SessionID {
		return proof, nil, false, errors.New("ANDROID_CAPTURE_BOOT_RETIREMENT_OWNER_CHANGED")
	}
	sourceGuards, err := n.captureNativeOwnerGuards(ctx, r.Capture.WorkspaceID, proof.Device, r.Plan.Owner)
	if err != nil {
		return proof, nil, false, err
	}
	guards := append(sourceGuards, store.Doc{Kind: "kernel_boot_retirement", ID: id, Workspace: r.Capture.WorkspaceID, Expected: &pr, ReadOnly: true})
	return proof, guards, true, nil
}

// Delivered client reservations consume the same capture generation's boot
// proof only after its actual endpoint/route and worker closures are checked.
func (n *Netplane) endpointBootRetirement(ctx context.Context, e contracts.NetworkAttemptEndpoint) (lifecycle.BootRetirement, []store.Doc, bool, error) {
	var proof lifecycle.BootRetirement
	if n.AndroidCapture == nil {
		return proof, nil, false, nil
	}
	r, err := n.AndroidCapture.attemptRecord(ctx, e.WorkspaceID, e.RunID, e.AttemptID, e.BindingID)
	if errors.Is(err, store.ErrNotFound) {
		return proof, nil, false, nil
	}
	if err != nil {
		return proof, nil, false, err
	}
	proof, docs, found, err := n.captureBootRetirement(ctx, r)
	if err != nil || !found {
		return proof, nil, false, err
	}
	if r.Ownership.EndpointID != e.EndpointID || r.Ownership.RouteID != e.RouteID || r.Capture.Owner.DeviceID != e.DeviceID || r.Capture.SessionID != e.SessionID || r.Ownership.Client.AppID != e.AppID || r.Ownership.Client.DefinitionHash != e.DefinitionHash || r.Ownership.Client.ClientGeneration != e.ClientGeneration || r.Capture.State != "closed" || r.Pending {
		return proof, nil, false, errors.New("ANDROID_CAPTURE_BOOT_RETIREMENT_OWNER_CHANGED")
	}
	if err = n.AndroidCapture.attemptClosedProof(ctx, r); err != nil {
		return proof, nil, false, err
	}
	return proof, docs, true, nil
}
