package netplane

import (
	"context"
	"errors"
	"log/slog"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Close stops the native iOS packet tunnel, its host carrier and the carrier
// route, then releases the device capture slot.
func (s *IOSPacketCaptureService) Close(ctx context.Context, workspace, id string) error {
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
		if err := s.save(ctx, r, "network.ios_packet_capture_closing", nil); err != nil {
			unlock()
			return err
		}
	}
	unlock()
	if r.StopRequestID == "" && r.Plan.PlanHash != "" && r.Result.State != "closed" {
		if _, err := s.mutate(ctx, r, "stop", store.ID("capture_stop")); err != nil {
			slog.Warn("ios packet capture stop failed", "captureId", id, "error", err)
		}
	}
	if r.CarrierID != "" {
		if _, err := s.n.retireCaptureCarrier(ctx, workspace, r.CarrierID, false); err != nil {
			slog.Warn("ios packet capture carrier stop failed", "captureId", id, "error", err)
		}
		var carrier contracts.NetworkCaptureCarrier
		if _, err := s.n.DB.GetInWorkspace(ctx, "network_capture_carrier", r.CarrierID, workspace, &carrier); err == nil {
			if err := s.n.closeCaptureCarrierRoute(ctx, carrier); err != nil {
				slog.Warn("ios packet capture carrier route close failed", "captureId", id, "error", err)
			}
		}
	}
	return s.markClosed(ctx, workspace, id)
}

func (s *IOSPacketCaptureService) markClosed(ctx context.Context, workspace, id string) error {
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
	proof := "ios-packet-vpn-closed:" + id + ":" + captureHash([]any{r.Plan.Owner, r.Plan.PlanHash, r.Result})
	r.Closed, r.Closing, r.Pending, r.ProofRef = true, false, false, proof
	docs := []store.Doc{{Kind: "ios_packet_capture", ID: id, Workspace: workspace, Value: r, Expected: &revision}}
	var closure contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(persist, "closure", iosPacketCaptureResource(r).ResourceID, workspace, &closure)
	if err == nil {
		closure.Status, closure.ProofRef = "closed", proof
		docs = append(docs, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: workspace, Value: closure, Expected: &cr})
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	var owner iosPacketCaptureOwner
	or, err := s.n.DB.Get(persist, "ios_packet_capture_owner", r.Device.DeviceID, &owner)
	if err == nil && owner.CaptureID == id {
		owner.CaptureID, owner.WorkspaceID = "", ""
		docs = append(docs, store.Doc{Kind: "ios_packet_capture_owner", ID: owner.DeviceID, Value: owner, Expected: &or})
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return s.n.DB.Batch(persist, docs, "network.ios_packet_capture_retired", r.BindingID, iosPacketCaptureEvent(r))
}

// drain imports the finite native event prefix up to the recorded high
// watermark. Traffic itself is delivered by the host packet carrier.
func (s *IOSPacketCaptureService) drain(ctx context.Context, r iosPacketCaptureRecord) (iosPacketCaptureRecord, error) {
	target, err := captureSequence(r.EventHigh)
	if err != nil {
		return r, err
	}
	for {
		after, err := captureSequence(r.EventAfter)
		if err != nil {
			return r, err
		}
		if after >= target {
			return r, nil
		}
		current, revision, readErr := s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
		if readErr != nil {
			return r, readErr
		}
		if captureHash(current) != captureHash(r) {
			return current, store.ErrConflict
		}
		q := contracts.NativeNetworkCaptureEventsRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, After: r.EventAfter, Limit: 100}
		observer, err := s.observationDevice(ctx, r)
		if err != nil {
			return r, err
		}
		page, err := s.config.Adapter.NetworkCaptureEvents(ctx, observer, q)
		if err != nil {
			return r, err
		}
		persist, cancel := capturePersistence(ctx)
		docs := make([]store.Doc, 0, len(page.Events)+1)
		for _, event := range page.Events {
			docs = append(docs, store.Doc{Kind: "ios_packet_capture_event", ID: r.Plan.Owner.CaptureID + ":" + event.Sequence, Workspace: r.WorkspaceID, CreateOnly: true, Value: event})
		}
		r.EventAfter, r.EventHigh = page.NextAfter, page.EventHighWatermark
		docs = append(docs, store.Doc{Kind: "ios_packet_capture", ID: r.Plan.Owner.CaptureID, Workspace: r.WorkspaceID, Expected: &revision, Value: r})
		err = s.n.DB.Batch(persist, docs, "network.ios_packet_capture_events", r.BindingID, iosPacketCaptureEvent(r))
		cancel()
		if err != nil {
			return r, err
		}
	}
}

func (s *IOSPacketCaptureService) running(ctx context.Context, r iosPacketCaptureRecord) error {
	latest, _, err := s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if err != nil {
		return err
	}
	if latest.Closing || latest.Closed || latest.Pending || latest.StopRequestID != "" || latest.ErrorCode != "" || latest.Result.State != "active" || latest.Result.Permission != "granted" || latest.Result.Operation.Kind != "start" || latest.Result.Operation.State != "completed" {
		return errors.New("IOS_PACKET_CAPTURE_NOT_RUNNING")
	}
	return s.n.captureCarrierReady(ctx, latest.CarrierID)
}

func (s *IOSPacketCaptureService) attemptRecord(ctx context.Context, workspace, bindingID, attemptID string) (iosPacketCaptureRecord, error) {
	var window iosPacketWindow
	if _, err := s.n.DB.GetInWorkspace(ctx, "ios_packet_window", attemptID, workspace, &window); err != nil {
		return iosPacketCaptureRecord{}, err
	}
	r, _, err := s.record(ctx, workspace, window.CaptureID)
	if err == nil && (r.AttemptID != attemptID || r.BindingID != window.BindingID || r.RunID != window.RunID || r.Plan.Owner.NetworkSessionID != window.SessionID) {
		err = errors.New("IOS_PACKET_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	return r, err
}

func (s *IOSPacketCaptureService) SyncAttempt(ctx context.Context, workspace, bindingID string) error {
	var binding contracts.Binding
	if _, err := s.n.DB.GetInWorkspace(ctx, "binding", bindingID, workspace, &binding); err != nil {
		return err
	}
	r, err := s.attemptRecord(ctx, workspace, bindingID, binding.AttemptID)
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

// RecoverReadOnly closes every iOS packet capture and configuration lease left
// by a previous Engine process.
func (s *IOSPacketCaptureService) RecoverReadOnly(ctx context.Context) error {
	rows, err := s.n.DB.List(ctx, "ios_packet_capture", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var r iosPacketCaptureRecord
		if err := contracts.DecodeJSON(raw, &r); err != nil {
			return err
		}
		if r.Closed {
			continue
		}
		if err := s.Close(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID); err != nil {
			slog.Warn("ios packet capture left by previous run", "captureId", r.Plan.Owner.CaptureID, "error", err)
		}
	}
	leaseRows, err := s.n.DB.List(ctx, "ios_packet_configuration_lease", "")
	if err != nil {
		return err
	}
	for _, raw := range leaseRows {
		var lease iosPacketConfigurationLease
		if err := contracts.DecodeJSON(raw, &lease); err != nil {
			return err
		}
		if lease.Closed {
			continue
		}
		if err := s.RestoreSession(ctx, lease.WorkspaceID, lease.SessionID); err != nil {
			slog.Warn("ios packet configuration lease left by previous run", "sessionId", lease.SessionID, "error", err)
		}
	}
	return nil
}

// boundSourceController returns the current Agent control source that owns the
// capture's persistent extension generation.
func (s *IOSPacketCaptureService) boundSourceController(ctx context.Context, r iosPacketCaptureRecord, restoringConfiguration bool) (contracts.Device, string, []store.Doc, error) {
	current, err := s.n.captureControlDevice(ctx, r.Device)
	if err != nil {
		return current, "", nil, err
	}
	if current.Platform != "ios" || current.DeviceID != r.Device.DeviceID || current.PlatformIdentityRef != r.Device.PlatformIdentityRef || current.IosAgentControl.ControlPreparationID == "" || current.IosAgentControl.State != "ready" || r.Plan.IOSPacketTunnelPlan == nil {
		return current, "", nil, errors.New("IOS_PACKET_SOURCE_CONTROLLER_MISMATCH")
	}
	var original, carrier contracts.PreparationRecord
	if _, err := s.n.DB.GetInWorkspace(ctx, "preparation", r.Plan.Owner.PreparationID, r.WorkspaceID, &original); err != nil {
		return current, "", nil, err
	}
	cr, err := s.n.DB.GetInWorkspace(ctx, "preparation", current.IosAgentControl.ControlPreparationID, r.WorkspaceID, &carrier)
	if err != nil {
		return current, "", nil, err
	}
	closingForRestore := restoringConfiguration && carrier.State == "closing" && carrier.Kind == "agent_control"
	if (carrier.State != "completed" && !closingForRestore) || original.DeviceID != current.DeviceID || carrier.DeviceID != current.DeviceID {
		return current, "", nil, errors.New("IOS_PACKET_SOURCE_CONTROLLER_NOT_READY")
	}
	docs := []store.Doc{{Kind: "preparation", ID: original.PreparationID, Workspace: r.WorkspaceID, ReadOnly: true}}
	if carrier.PreparationID != original.PreparationID {
		docs = append(docs, store.Doc{Kind: "preparation", ID: carrier.PreparationID, Workspace: r.WorkspaceID, Expected: &cr, ReadOnly: true})
	}
	return current, carrier.PreparationID, docs, nil
}

// controlSourceClosed reports whether the original Agent control source has
// released its resources.
func (s *IOSPacketCaptureService) controlSourceClosed(ctx context.Context, r iosPacketCaptureRecord) ([]store.Doc, []string, bool, error) {
	var prep contracts.PreparationRecord
	revision, err := s.n.DB.GetInWorkspace(ctx, "preparation", r.Plan.Owner.PreparationID, r.WorkspaceID, &prep)
	if err != nil {
		return nil, nil, false, err
	}
	if prep.Kind != "agent_control" {
		return nil, nil, false, errors.New("IOS_AGENT_CONTROL_SOURCE_REQUIRED")
	}
	if prep.State != "resources_closed" {
		return nil, nil, false, nil
	}
	docs := []store.Doc{{Kind: "preparation", ID: prep.PreparationID, Workspace: r.WorkspaceID, Expected: &revision, ReadOnly: true}}
	var proofs []string
	for _, resource := range prep.Resources {
		if resource.Status != "closed" || resource.ProofRef == "" {
			return nil, nil, false, errors.New("IOS_AGENT_CONTROL_SOURCE_UNCONFIRMED")
		}
		if resource.Kind != "ios_agent_control" {
			continue
		}
		proofs = append(proofs, resource.ProofRef)
	}
	if len(proofs) != 1 {
		return nil, nil, false, errors.New("IOS_AGENT_CONTROL_SOURCE_UNCONFIRMED")
	}
	return docs, proofs, true, nil
}
