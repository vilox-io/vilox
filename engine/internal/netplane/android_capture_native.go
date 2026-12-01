package netplane

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// receive records the native result of one admitted operation. There is no
// journal to reconcile: the latest result is the capture's state.
func (s *AndroidCaptureService) receive(ctx context.Context, dispatched androidCaptureRecord, _ int64, result contracts.NativeNetworkCaptureResult, callErr error) (contracts.AndroidNetworkCapture, error) {
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	r, revision, err := s.record(persist, dispatched.Capture.WorkspaceID, dispatched.Capture.CaptureID)
	if err != nil {
		return r.Capture, err
	}
	if r.Capture.State == "closed" {
		return r.Capture, callErr
	}
	if callErr != nil {
		r.Capture.State, r.Capture.ErrorCode = "failed", "ANDROID_CAPTURE_NATIVE_FAILED"
		r.Pending = false
		if err := s.saveCaptureLocked(persist, r, revision, "network.android_capture_failed"); err != nil {
			return r.Capture, errors.Join(callErr, err)
		}
		return r.Capture, callErr
	}
	applyAndroidCaptureResult(&r, result)
	if err := s.saveCaptureLocked(persist, r, revision, "network.android_capture_observed"); err != nil {
		return r.Capture, err
	}
	return r.Capture, nil
}

func applyAndroidCaptureResult(r *androidCaptureRecord, result contracts.NativeNetworkCaptureResult) {
	c := &r.Capture
	if result.CaptureID != "" && result.CaptureID != c.CaptureID {
		c.State, c.ErrorCode, r.Pending = "failed", "ANDROID_CAPTURE_RESULT_OWNER_CHANGED", false
		return
	}
	if result.PlanHash != "" {
		r.Plan.PlanHash = result.PlanHash
	}
	if len(r.Plan.ActualApps) == 0 && len(result.ActualApps) != 0 {
		r.Plan.ActualApps = slices.Clone(result.ActualApps)
	}
	c.NativeResult = result
	r.Pending = false
	c.ErrorCode = ""
	if result.Error != "" {
		c.ErrorCode = "ANDROID_CAPTURE_NATIVE_FAILED"
	}
	switch result.State {
	case "active":
		c.State = "running"
	case "closed":
		c.State = "closed"
		c.ProofRef = "android-vpn-closed:" + c.CaptureID
	case "retiring", "stopping":
		c.State = "stopping"
	case "prepared", "consent_required", "consent_denied", "starting":
		c.State = result.State
	case "failed", "unknown", "":
		c.State = "failed"
		if c.ErrorCode == "" {
			c.ErrorCode = "ANDROID_CAPTURE_NATIVE_FAILED"
		}
	default:
		c.State, c.ErrorCode = "failed", "ANDROID_CAPTURE_NATIVE_STATE_INVALID"
	}
	if result.EventHighWatermark != "" {
		c.EventHigh = result.EventHighWatermark
	}
	c.UpdatedAt = store.Now()
}

func (s *AndroidCaptureService) saveCaptureLocked(ctx context.Context, r androidCaptureRecord, revision int64, event string) error {
	docs := []store.Doc{{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: r.Capture.WorkspaceID, Value: r, Expected: &revision}}
	lifecycle, err := s.captureLifecycleDocs(ctx, r)
	if err != nil {
		return err
	}
	docs = append(docs, lifecycle...)
	return s.n.DB.Batch(ctx, docs, event, r.Capture.CaptureID, captureEvent(r))
}

func (s *AndroidCaptureService) captureLifecycleDocs(ctx context.Context, r androidCaptureRecord) ([]store.Doc, error) {
	docs := []store.Doc{}
	var closure contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(ctx, "closure", r.Capture.ResourceID, r.Capture.WorkspaceID, &closure)
	if err == nil {
		switch r.Capture.State {
		case "closed":
			closure.Status, closure.ProofRef = "closed", r.Capture.ProofRef
		case "failed":
			closure.Status, closure.Reason = "failed", r.Capture.ErrorCode
		default:
			closure.Status = "pending"
		}
		docs = append(docs, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: r.Capture.WorkspaceID, Value: closure, Expected: &cr})
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if r.Capture.State != "closed" {
		return docs, nil
	}
	var owner androidCaptureOwner
	or, err := s.n.DB.Get(ctx, "android_capture_owner", r.Capture.Owner.DeviceID, &owner)
	if err == nil && owner.CaptureID == r.Capture.CaptureID {
		owner.CaptureID, owner.WorkspaceID = "", ""
		docs = append(docs, store.Doc{Kind: "android_capture_owner", ID: owner.DeviceID, Value: owner, Expected: &or})
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return docs, nil
}

// Status reads the original native operation without dispatching a mutation.
func (s *AndroidCaptureService) Status(ctx context.Context, p authz.Principal, workspace, id, originalRequestID string) (contracts.AndroidNetworkCapture, error) {
	return s.ownedStatus(ctx, p, workspace, id, originalRequestID, false)
}

func (s *AndroidCaptureService) ownedStatus(ctx context.Context, p authz.Principal, workspace, id, originalRequestID string, wait bool) (contracts.AndroidNetworkCapture, error) {
	r, _, err := s.owned(ctx, p, workspace, id, "view")
	if err != nil {
		return r.Capture, err
	}
	return s.observeStatus(ctx, workspace, id, originalRequestID, wait)
}

func (s *AndroidCaptureService) status(ctx context.Context, workspace, id, originalRequestID string) (contracts.AndroidNetworkCapture, error) {
	return s.observeStatus(ctx, workspace, id, originalRequestID, false)
}

func (s *AndroidCaptureService) waitStatus(ctx context.Context, workspace, id, originalRequestID string) (contracts.AndroidNetworkCapture, error) {
	return s.observeStatus(ctx, workspace, id, originalRequestID, true)
}

func (s *AndroidCaptureService) observeStatus(ctx context.Context, workspace, id, originalRequestID string, wait bool) (contracts.AndroidNetworkCapture, error) {
	s.n.mu.Lock()
	r, revision, err := s.record(ctx, workspace, id)
	s.n.mu.Unlock()
	if err != nil || r.Capture.State == "closed" {
		return r.Capture, err
	}
	if originalRequestID != "" && originalRequestID != r.LastRequestID {
		return r.Capture, errors.New("ANDROID_CAPTURE_ORIGINAL_REQUEST_REQUIRED")
	}
	readCtx, closeObserver, err := s.sourceObservation(ctx, r)
	if err != nil {
		return r.Capture, err
	}
	defer func() { _ = closeObserver() }()
	request := contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: originalRequestID, WaitForSettlement: wait}
	reader := s.captureReader(readCtx)
	var ticker *time.Ticker
	if wait {
		ticker = time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
	}
	for {
		result, callErr := reader.NetworkCaptureStatus(readCtx, captureReadDevice(readCtx, r.Device), r.Plan, request)
		if callErr != nil && ctx.Err() != nil {
			return r.Capture, ctx.Err()
		}
		c, err := s.receive(ctx, r, revision, result, callErr)
		if err != nil || !wait || result.State != "starting" && result.State != "stopping" && result.State != "retiring" {
			return c, err
		}
		select {
		case <-ctx.Done():
			return c, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *AndroidCaptureService) Events(ctx context.Context, p authz.Principal, workspace, id string, limit int64) (contracts.NativeNetworkCaptureEventsResult, error) {
	if _, _, err := s.owned(ctx, p, workspace, id, "network.manual"); err != nil {
		return contracts.NativeNetworkCaptureEventsResult{}, err
	}
	return s.events(ctx, workspace, id, limit)
}

func (s *AndroidCaptureService) events(ctx context.Context, workspace, id string, limit int64) (result contracts.NativeNetworkCaptureEventsResult, resultErr error) {
	s.n.mu.Lock()
	r, _, err := s.record(ctx, workspace, id)
	s.n.mu.Unlock()
	if err != nil {
		return result, err
	}
	q := contracts.NativeNetworkCaptureEventsRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, After: r.Capture.EventAfter, Limit: limit}
	if r.Capture.State == "closed" {
		return contracts.NativeNetworkCaptureEventsResult{ProtocolVersion: q.ProtocolVersion, Owner: q.Owner, EventHighWatermark: r.Capture.EventHigh, NextAfter: r.Capture.EventAfter, Events: []contracts.NativeNetworkCaptureEvent{}}, nil
	}
	readCtx, closeObserver, err := s.sourceObservation(ctx, r)
	if err != nil {
		return result, err
	}
	defer func() { resultErr = errors.Join(resultErr, closeObserver()) }()
	page, err := s.captureReader(readCtx).NetworkCaptureEvents(readCtx, captureReadDevice(readCtx, r.Device), q)
	if err != nil {
		return page, err
	}
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	latest, revision, err := s.record(ctx, workspace, id)
	if err != nil {
		return page, err
	}
	docs := make([]store.Doc, 0, len(page.Events))
	for _, event := range page.Events {
		docs = append(docs, store.Doc{Kind: "android_capture_event", ID: id + ":" + event.Sequence, Workspace: workspace, Value: event, CreateOnly: true})
	}
	latest.Capture.EventAfter, latest.Capture.EventHigh = page.NextAfter, page.EventHighWatermark
	docs = append(docs, store.Doc{Kind: "android_capture", ID: latest.Capture.CaptureID, Workspace: workspace, Value: latest, Expected: &revision})
	return page, s.n.DB.Batch(ctx, docs, "network.android_capture_events", id, captureEvent(latest))
}

// drain imports the finite native event prefix up to the target watermark.
func (s *AndroidCaptureService) drain(ctx context.Context, workspace, id, target string) (contracts.AndroidNetworkCapture, error) {
	high, err := captureSequence(target)
	if err != nil {
		return contracts.AndroidNetworkCapture{}, err
	}
	for {
		r, _, err := s.record(ctx, workspace, id)
		if err != nil {
			return r.Capture, err
		}
		after, err := captureSequence(r.Capture.EventAfter)
		if err != nil || after >= high || r.Capture.State == "closed" {
			return r.Capture, err
		}
		if _, err := s.events(ctx, workspace, id, 100); err != nil {
			return r.Capture, err
		}
	}
}

// closeCapture stops the native VPN now and records the release. A native
// failure is logged; the device-side route and proxy are still removed by the
// caller, and there is no later reconciliation state.
func (s *AndroidCaptureService) closeCapture(ctx context.Context, r androidCaptureRecord) error {
	if r.Capture.State == "closed" {
		return s.attemptClosedProof(ctx, r)
	}
	if r.Plan.PlanHash == "" || r.Capture.StopIntent.RequestID != "" {
		return s.markCaptureClosed(ctx, r, "android-vpn-stop-unavailable:"+r.Capture.CaptureID)
	}
	budget := int64(0)
	if deadline, ok := ctx.Deadline(); ok {
		budget = max(0, time.Until(deadline).Milliseconds())
	}
	c, err := s.mutate(ctx, authz.Principal{}, r.Capture.WorkspaceID, r.Capture.CaptureID, store.ID("capture_close"), "stop", budget, true)
	if err != nil {
		slog.Warn("android capture stop failed", "captureId", r.Capture.CaptureID, "error", err)
	}
	if c.State == "closed" {
		return nil
	}
	return s.markCaptureClosed(ctx, r, "android-vpn-stop-unconfirmed:"+r.Capture.CaptureID)
}

func (s *AndroidCaptureService) markCaptureClosed(ctx context.Context, expected androidCaptureRecord, proof string) error {
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	r, revision, err := s.record(ctx, expected.Capture.WorkspaceID, expected.Capture.CaptureID)
	if err != nil {
		return err
	}
	if r.Capture.State == "closed" {
		return nil
	}
	r.Capture.State, r.Capture.ProofRef, r.Capture.UpdatedAt = "closed", proof, store.Now()
	r.Pending = false
	docs := []store.Doc{{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: r.Capture.WorkspaceID, Value: r, Expected: &revision}}
	lifecycle, err := s.captureLifecycleDocs(ctx, r)
	if err != nil {
		return err
	}
	docs = append(docs, lifecycle...)
	return s.n.DB.Batch(ctx, docs, "network.android_capture_closed", r.Capture.CaptureID, captureEvent(r))
}
