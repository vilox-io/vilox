package netplane

import (
	"context"
	"errors"
	"log/slog"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Close stops the native Harmony VPN, its host carrier and the carrier route.
// Errors are logged: a capture never outlives the Session that owns it.
func (s *HarmonyCaptureService) Close(ctx context.Context, workspace, id string) error {
	unlock := s.lock(id)
	r, _, err := s.record(ctx, workspace, id)
	if err != nil {
		unlock()
		return err
	}
	if r.Closed {
		unlock()
		return nil
	}
	if !r.Closing {
		r.Closing = true
		if err := s.save(ctx, r, "network.harmony_capture_closing", nil); err != nil {
			unlock()
			return err
		}
	}
	unlock()
	if r.StopRequestID == "" && r.Plan.PlanHash != "" && r.Result.State != "closed" {
		if _, err := s.mutate(ctx, r, "stop", store.ID("capture_stop")); err != nil {
			slog.Warn("harmony capture stop failed", "captureId", id, "error", err)
		}
	}
	if r.CarrierID != "" {
		if _, err := s.n.retireCaptureCarrier(ctx, workspace, r.CarrierID, false); err != nil {
			slog.Warn("harmony capture carrier stop failed", "captureId", id, "error", err)
		}
		var carrier contracts.NetworkCaptureCarrier
		if _, err := s.n.DB.GetInWorkspace(ctx, "network_capture_carrier", r.CarrierID, workspace, &carrier); err == nil {
			if err := s.n.closeCaptureCarrierRoute(ctx, carrier); err != nil {
				slog.Warn("harmony capture carrier route close failed", "captureId", id, "error", err)
			}
		}
	}
	return s.markClosed(ctx, workspace, id)
}

func (s *HarmonyCaptureService) markClosed(ctx context.Context, workspace, id string) error {
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	unlock := s.lock(id)
	defer unlock()
	r, revision, err := s.record(persist, workspace, id)
	if err != nil {
		return err
	}
	if r.Closed {
		return nil
	}
	proof := "harmony-vpn-closed:" + id + ":" + captureHash([]any{r.Plan.Owner, r.Plan.PlanHash, r.Result})
	r.Closed, r.Closing, r.Pending, r.ProofRef = true, false, false, proof
	docs := []store.Doc{{Kind: "harmony_capture", ID: id, Workspace: workspace, Value: r, Expected: &revision}}
	var closure contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(persist, "closure", harmonyCaptureResource(r).ResourceID, workspace, &closure)
	if err == nil {
		closure.Status, closure.ProofRef = "closed", proof
		docs = append(docs, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Value: closure, Expected: &cr})
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	var owner harmonyCaptureOwner
	or, err := s.n.DB.Get(persist, "harmony_capture_owner", r.Device.DeviceID, &owner)
	if err == nil && owner.CaptureID == id {
		owner.CaptureID, owner.WorkspaceID = "", ""
		docs = append(docs, store.Doc{Kind: "harmony_capture_owner", ID: owner.DeviceID, Value: owner, Expected: &or})
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return s.n.DB.Batch(persist, docs, "network.harmony_capture_retired", r.BindingID, harmonyCaptureEvent(r))
}

// drain reads the remaining native events into the capture cursor. The packet
// carrier already delivers the traffic that matters; this only keeps the
// native journal position current.
func (s *HarmonyCaptureService) drain(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
	latest, _, err := s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if err != nil {
		return r, err
	}
	if latest.Closed {
		return latest, nil
	}
	return s.status(ctx, latest)
}

func (s *HarmonyCaptureService) running(ctx context.Context, r harmonyCaptureRecord) error {
	latest, _, err := s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if err != nil {
		return err
	}
	if latest.Closing || latest.Closed || latest.Pending || latest.StopRequestID != "" || latest.ErrorCode != "" || latest.Result.State != "active" || !latest.Result.AppScopeApplied || latest.Result.Permission != "granted" || latest.Result.Operation.Kind != "start" || latest.Result.Operation.State != "completed" {
		return errors.New("HARMONY_CAPTURE_NOT_RUNNING")
	}
	return s.n.captureCarrierReady(ctx, latest.CarrierID)
}

func (s *HarmonyCaptureService) attemptRecord(ctx context.Context, workspace, bindingID, attemptID string) (harmonyCaptureRecord, error) {
	var index struct {
		CaptureID string `json:"captureId"`
		BindingID string `json:"bindingId"`
		RunID     string `json:"runId"`
	}
	if _, err := s.n.DB.GetInWorkspace(ctx, "harmony_attempt_capture", attemptID, workspace, &index); err != nil {
		return harmonyCaptureRecord{}, err
	}
	r, _, err := s.record(ctx, workspace, index.CaptureID)
	if err == nil && (r.AttemptID != attemptID || r.BindingID != bindingID || index.BindingID != bindingID || r.RunID != index.RunID) {
		err = errors.New("HARMONY_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	return r, err
}

func (s *HarmonyCaptureService) SyncAttempt(ctx context.Context, workspace, bindingID string) error {
	var b contracts.Binding
	if _, err := s.n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &b); err != nil {
		return err
	}
	r, err := s.attemptRecord(ctx, workspace, bindingID, b.AttemptID)
	if err != nil {
		return err
	}
	r, err = s.status(ctx, r)
	if err != nil {
		return err
	}
	if err = s.running(ctx, r); err != nil {
		return err
	}
	_, err = s.guards(ctx, r, false)
	return err
}

// RecoverReadOnly closes every Harmony capture left by a previous Engine.
func (s *HarmonyCaptureService) RecoverReadOnly(ctx context.Context) error {
	carrierRows, err := s.n.DB.List(ctx, "network_capture_carrier", "")
	if err != nil {
		return err
	}
	for _, raw := range carrierRows {
		var carrier contracts.NetworkCaptureCarrier
		if err := contracts.DecodeJSON(raw, &carrier); err != nil {
			return err
		}
		if carrier.State == "closed" {
			continue
		}
		if _, err := s.n.retireCaptureCarrier(ctx, carrier.WorkspaceID, carrier.CarrierID, true); err != nil {
			slog.Warn("harmony carrier left by previous run", "carrierId", carrier.CarrierID, "error", err)
		}
		if err := s.n.closeCaptureCarrierRoute(ctx, carrier); err != nil {
			slog.Warn("harmony carrier route left by previous run", "carrierId", carrier.CarrierID, "error", err)
		}
	}
	rows, err := s.n.DB.List(ctx, "harmony_capture", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var r harmonyCaptureRecord
		if err := contracts.DecodeJSON(raw, &r); err != nil {
			return err
		}
		if r.Closed {
			continue
		}
		if err := s.Close(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID); err != nil {
			slog.Warn("harmony capture left by previous run", "captureId", r.Plan.Owner.CaptureID, "error", err)
		}
	}
	return nil
}
