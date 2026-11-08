package netplane

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Recovery walks one owner index row per device, not historical captures or
// event payloads. Native effects are observed only, including lost prepare.
func (s *AndroidCaptureService) RecoverReadOnly(ctx context.Context) ([]contracts.AndroidNetworkCapture, error) {
	rows, err := s.n.DB.List(ctx, "android_capture_owner", "")
	if err != nil {
		return nil, err
	}
	out := []contracts.AndroidNetworkCapture{}
	var failures error
	for _, raw := range rows {
		var owner androidCaptureOwner
		if err := contracts.DecodeJSON(raw, &owner); err != nil {
			return out, err
		}
		if owner.CaptureID == "" {
			continue
		}
		r, _, err := s.record(ctx, owner.WorkspaceID, owner.CaptureID)
		if err == nil && r.Capture.Owner.DeviceID != owner.DeviceID {
			err = errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED")
		}
		if err == nil {
			var c contracts.AndroidNetworkCapture
			c, err = s.status(ctx, owner.WorkspaceID, owner.CaptureID, r.LastRequestID)
			out = append(out, c)
		}
		if _, isolated := err.(*androidCaptureUncertainty); isolated {
			continue
		}
		failures = errors.Join(failures, err)
	}
	return out, failures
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
