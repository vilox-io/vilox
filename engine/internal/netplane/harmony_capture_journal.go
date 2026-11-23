package netplane

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// Drain an observed finite native watermark. These journal events describe
// platform resources; actual HTTP bodies are produced only by host ingress.
func (s *HarmonyCaptureService) drain(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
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
		if err == nil {
			err = validateCapturePage(q, page)
		}
		if err != nil {
			gap := harmonyCaptureEvent(r)
			gap["reason"] = "harmony_native_journal_unconfirmed"
			r.ErrorCode = "HARMONY_CAPTURE_JOURNAL_UNCONFIRMED"
			persist, cancel := capturePersistence(ctx)
			persistErr := s.n.DB.Batch(persist, []store.Doc{{Kind: "harmony_capture", ID: r.Plan.Owner.CaptureID, Workspace: r.WorkspaceID, Expected: &revision, Value: r}}, "network.capture_gap", r.BindingID, gap)
			cancel()
			return r, errors.Join(err, persistErr)
		}
		high, _ := captureSequence(page.EventHighWatermark)
		previous, _ := captureSequence(r.EventHigh)
		// Prepared/awaiting-consent captures have no packet producers yet, but
		// their lifecycle journal remains live. Only a closed source fixes its
		// final watermark; a foreground consent may append before this read.
		if high < previous || r.Result.State == "closed" && r.Result.ProducersRetired && page.EventHighWatermark != r.Result.EventHighWatermark {
			return r, errors.New("HARMONY_CAPTURE_FINAL_EVENT_HIGH_CHANGED")
		}
		persist, cancel := capturePersistence(ctx)
		docs := make([]store.Doc, 0, len(page.Events)+1)
		var gap map[string]any
		for _, event := range page.Events {
			docs = append(docs, store.Doc{Kind: "harmony_capture_event", ID: r.Plan.Owner.CaptureID + ":" + event.Sequence, Workspace: r.WorkspaceID, CreateOnly: true, Value: event})
			if gap == nil && harmonyNativeGap(event.EventJson) {
				gap = harmonyCaptureEvent(r)
				gap["reason"] = "harmony_native_capture_unconfirmed"
				gap["nativeEventSequence"] = event.Sequence
				gap["sha256"] = event.Sha256
			}
		}
		r.EventAfter, r.EventHigh = page.NextAfter, page.EventHighWatermark
		docs = append(docs, store.Doc{Kind: "harmony_capture", ID: r.Plan.Owner.CaptureID, Workspace: r.WorkspaceID, Expected: &revision, Value: r})
		kind, data := "network.harmony_capture_events", harmonyCaptureEvent(r)
		if gap != nil {
			kind, data = "network.capture_gap", gap
		}
		err = s.n.DB.Batch(persist, docs, kind, r.BindingID, data)
		cancel()
		if err != nil {
			return r, err
		}
		// Keep the original target finite. A newer announced high watermark is
		// retained and the caller explicitly synchronizes it before completion.
	}
}

func harmonyNativeGap(raw string) bool {
	var e struct {
		Kind  string `json:"kind"`
		Facts struct {
			State string `json:"state"`
			Error string `json:"error"`
		} `json:"facts"`
	}
	if json.Unmarshal([]byte(raw), &e) != nil || e.Kind != "capture_state" {
		return true
	}
	if e.Facts.Error != "" {
		return true
	}
	switch e.Facts.State {
	case "prepared", "consent_required", "consent_denied", "starting", "active", "stopping", "retiring", "closed":
		return false
	default:
		return true
	}
}

func (s *HarmonyCaptureService) Close(ctx context.Context, workspace, id string) error {
	if err := s.retireCapture(ctx, workspace, id); err != nil {
		return err
	}
	r, _, err := s.record(ctx, workspace, id)
	if err != nil {
		return err
	}
	// The retired source no longer owns capture admission. Its exact orphan
	// route remains this Session's independent cleanup obligation.
	return s.closeRetiredCaptureRoute(ctx, r)
}

// Retire only the native capture, its finite journal, and joined host packet
// producers. Preparation closure does not own the Session's remote route.
func (s *HarmonyCaptureService) retireCapture(ctx context.Context, workspace, id string) error {
	admissionUnlock := s.lock(id)
	r, _, err := s.record(ctx, workspace, id)
	if err != nil {
		admissionUnlock()
		return err
	}
	if r.Closed {
		admissionUnlock()
		return nil
	}
	preAdmissionClosed := harmonyCapturePreAdmissionClosed(r)
	if r.SourceRetirement != nil && !sourceRetirementComplete(r) && !preAdmissionClosed {
		admissionUnlock()
		return errors.New("NETWORK_CAPTURE_SOURCE_RETIREMENT_IN_PROGRESS")
	}
	if r.SourceRetirement != nil && !preAdmissionClosed {
		ctx = context.WithValue(ctx, sourceCaptureObservationKey{}, r.SourceRetirement.RequestID)
	}
	if !r.Closing {
		r.Closing = true
		if err = s.save(ctx, r, "network.harmony_capture_closing", nil); err != nil {
			admissionUnlock()
			return err
		}
	}
	admissionUnlock()
	settle := func(bound context.Context) error {
		var settleErr error
		r, settleErr = s.settleNativeCapture(bound, r)
		return settleErr
	}
	cleanup, cleanupOK := ctx.Value(preparationCaptureObservationKey{}).(preparationCaptureObservation)
	if cleanupOK && r.LastRequestID != "" && r.SourceRetirement == nil {
		if _, err = s.preparationCaptureCleanupGuards(ctx, r, cleanup); err != nil {
			return err
		}
		adapter, ok := s.config.Adapter.(interface {
			WithPreparationCaptureCleanup(context.Context, contracts.PreparationRecord, contracts.PreparationRecord, contracts.Device, providers.NetworkCapturePlan, func(context.Context) error) error
		})
		if !ok {
			return errors.New("HARMONY_CAPTURE_CLEANUP_UNAVAILABLE")
		}
		// The scoped Agent and any restored forward must actually join before
		// host producers or the durable capture owner can be released.
		source, _, sourceErr := s.n.captureNativeSource(ctx, r.WorkspaceID, cleanup.Device)
		if sourceErr != nil {
			return sourceErr
		}
		if source.PreparationID != r.Plan.Owner.PreparationID {
			return errors.New("HARMONY_CAPTURE_CLEANUP_OWNER_CHANGED")
		}
		err = adapter.WithPreparationCaptureCleanup(ctx, cleanup.Record, source, cleanup.Device, r.Plan, settle)
		if err == nil {
			_, err = s.preparationCaptureCleanupGuards(ctx, r, cleanup)
		}
	} else {
		err = settle(ctx)
	}
	if err != nil {
		return err
	}
	if r.CarrierID != "" {
		if _, err = s.n.retireCaptureCarrier(ctx, workspace, r.CarrierID, r.EngineInstance != s.config.EngineInstance); err != nil {
			return err
		}
	}
	return s.retireCaptureSlot(ctx, r)
}

func (s *HarmonyCaptureService) settleNativeCapture(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
	var err error
	if r.LastRequestID != "" {
		if harmonyPrepareRejectedBeforeAdmission(r) {
			return r, nil
		}
		if harmonyCapturePreAdmissionClosed(r) {
			if r.Pending || r.ErrorCode != r.Result.Error {
				r.Pending, r.ErrorCode = false, r.Result.Error
				if err = s.save(ctx, r, "network.harmony_capture_pre_admission_closed", nil); err != nil {
					return r, err
				}
			}
			return r, nil
		}
		if !(r.Pending && r.LastKind == "consent" && r.Plan.PlanHash != "") {
			r, err = s.status(ctx, r)
			if err != nil {
				return r, err
			}
		}
		if r.Plan.PlanHash == "" {
			if harmonyPrepareRejectedBeforeAdmission(r) {
				// A prepare rejected by local protocol validation never entered
				// the native plan. Preserve that failure and retire its host
				// carrier without inventing a native Stop or generation fence.
				return r, nil
			}
			return r, errors.New("HARMONY_CAPTURE_RECONCILIATION_REQUIRED")
		}
		if r.SourceRetirement != nil && !sourceRetirementComplete(r) {
			return r, errors.New("NETWORK_CAPTURE_SOURCE_RETIREMENT_IN_PROGRESS")
		}
		sourceRetired := sourceRetirementComplete(r)
		if r.StopRequestID == "" && !sourceRetired {
			// Another pending operation can block the first Stop admission.
			// An already admitted Stop was observed above; its running receipt
			// is retirement still unconfirmed, not permission to dispatch again.
			if r.Pending && r.LastKind != "consent" {
				return r, errors.New("HARMONY_CAPTURE_RECONCILIATION_REQUIRED")
			}
			r, err = s.mutate(ctx, r, "stop", store.ID("capture_stop"))
			if err != nil {
				return r, err
			}
		}
		if !sourceRetired && r.SourceRetirement == nil && r.StopRequestID != "" && r.Pending &&
			r.LastKind == "stop" && r.LastRequestID == r.StopRequestID && r.ErrorCode == "" && r.Result.Error == "" &&
			r.Result.Operation.RequestID == r.StopRequestID && r.Result.Operation.Kind == "stop" && r.Result.Operation.State == "running" &&
			(r.Result.State == "stopping" || r.Result.State == "retiring") {
			// The original Stop was dispatched once. Observe its journal-driven
			// settlement on the Runner using this same remaining caller deadline;
			// no actor handler, new request ID or repeated mutation participates.
			r, err = s.captureStatus(ctx, r, true)
			if err != nil {
				return r, err
			}
		}
		if r.Pending || r.Result.State != "closed" || !r.Result.TunClosed || !r.Result.ProducersRetired || !sourceRetired && (r.Result.Operation.RequestID != r.StopRequestID || r.Result.Operation.Kind != "stop" || r.Result.Operation.State != "completed") {
			return r, errors.New("HARMONY_CAPTURE_STOP_UNCONFIRMED")
		}
		proof := r.Result.AdmissionProof
		if proof == nil || proof.Generation != r.Plan.Owner.Generation || proof.PlanHash != r.Plan.PlanHash || proof.StopRequestID != r.StopRequestID ||
			(!sourceRetired && proof.Basis != "fenced_before_admission" && proof.Basis != "admitted_producers_drained") || r.Result.SystemConsent == nil {
			return r, errors.New("HARMONY_CAPTURE_STOP_UNCONFIRMED")
		}
		if r.EventAfter != r.EventHigh {
			r, err = s.drain(ctx, r)
			if err != nil {
				return r, err
			}
		}
		if r.EventAfter != r.EventHigh || r.EventHigh != r.Result.EventHighWatermark {
			return r, errors.New("HARMONY_CAPTURE_JOURNAL_UNCONFIRMED")
		}
	}
	return r, nil
}

// Publish only retirement of the exact capture source and its joined host
// packet producers. A separate route's pending cleanup cannot retain the whole
// device's capture slot, and closing it later cannot clear a subsequent owner.
func (s *HarmonyCaptureService) retireCaptureSlot(ctx context.Context, r harmonyCaptureRecord) error {
	workspace, id := r.WorkspaceID, r.Plan.Owner.CaptureID
	unlock := s.lock(id)
	defer unlock()
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	current, revision, err := s.record(persist, workspace, id)
	if err != nil {
		return err
	}
	if current.Closed {
		return nil
	}
	if current.SourceRetirement != nil && !sourceRetirementComplete(current) && !harmonyCapturePreAdmissionClosed(current) {
		return errors.New("NETWORK_CAPTURE_SOURCE_RETIREMENT_IN_PROGRESS")
	}
	if captureHash(current) != captureHash(r) {
		return store.ErrConflict
	}
	var resource contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(persist, "closure", harmonyCaptureResource(r).ResourceID, workspace, &resource)
	want := harmonyCaptureResource(r)
	if err != nil || resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata) {
		return errors.New("HARMONY_CAPTURE_CLOSURE_OWNER_CHANGED")
	}
	var owner harmonyCaptureOwner
	or, err := s.n.DB.Get(persist, "harmony_capture_owner", r.Device.DeviceID, &owner)
	if err != nil || owner.CaptureID != id || owner.WorkspaceID != workspace || owner.DeviceID != r.Device.DeviceID {
		return errors.New("HARMONY_CAPTURE_DEVICE_OWNER_CHANGED")
	}
	proofs := []string{}
	docs := []store.Doc{}
	if r.CarrierID != "" {
		var carrier contracts.NetworkCaptureCarrier
		carrierRevision, readErr := s.n.DB.GetInWorkspace(persist, "network_capture_carrier", r.CarrierID, workspace, &carrier)
		if readErr != nil {
			return readErr
		}
		var hostClosure contracts.ResourceClosure
		hostRevision, readErr := s.n.DB.GetInWorkspace(persist, "closure", carrier.ResourceID, workspace, &hostClosure)
		if readErr != nil {
			return readErr
		}
		hostResource := carrierResource(carrier)
		if carrier.CarrierID != r.CarrierID || carrier.Owner != r.Plan.Owner || carrier.State != "closed" ||
			hostClosure.Kind != hostResource.Kind || hostClosure.OwnerScope != hostResource.OwnerScope || hostClosure.OwnerID != hostResource.OwnerID || hostClosure.DeviceID != hostResource.DeviceID ||
			captureHash(hostClosure.Metadata) != captureHash(hostResource.Metadata) || hostClosure.Status != "closed" || hostClosure.ProofRef == "" {
			return errors.New("NETWORK_CAPTURE_CARRIER_RETIRE_UNCONFIRMED")
		}
		docs = append(docs, store.Doc{Kind: "network_capture_carrier", ID: carrier.CarrierID, Workspace: workspace, Expected: &carrierRevision, ReadOnly: true},
			store.Doc{Kind: "closure", ID: hostClosure.ResourceID, Workspace: workspace, Expected: &hostRevision, ReadOnly: true})
		proofs = append(proofs, hostClosure.ProofRef)
	}
	r.Closed, r.ProofRef = true, "harmony-vpn-retired:"+id+":"+captureHash([]any{r.Plan.Owner, r.Plan.PlanHash, r.Result, r.EventAfter, proofs})
	owner.CaptureID, owner.WorkspaceID = "", ""
	resource.Status, resource.ProofRef = "closed", r.ProofRef
	data := harmonyCaptureEvent(r)
	data["captureSourceRetired"], data["proofRef"] = true, r.ProofRef
	data["platformProofRefs"], data["nativeAdmitted"] = proofs, r.LastRequestID != ""
	docs = append(docs, store.Doc{Kind: "harmony_capture", ID: id, Workspace: workspace, Expected: &revision, Value: r}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Expected: &cr, Value: resource}, store.Doc{Kind: "harmony_capture_owner", ID: r.Device.DeviceID, Expected: &or, Value: owner})
	rootDocs, e := s.n.retireCaptureRootDocs(persist, workspace, id, r.Plan.Owner.Generation)
	if e != nil {
		return e
	}
	docs = append(docs, rootDocs...)
	return s.n.DB.Batch(persist, docs, "network.harmony_capture_retired", r.BindingID, data)
}

func (s *HarmonyCaptureService) closeRetiredCaptureRoute(ctx context.Context, r harmonyCaptureRecord) error {
	if r.CarrierID == "" {
		return nil
	}
	var carrier contracts.NetworkCaptureCarrier
	if _, err := s.n.DB.GetInWorkspace(ctx, "network_capture_carrier", r.CarrierID, r.WorkspaceID, &carrier); err != nil {
		return err
	}
	if carrier.CarrierID != r.CarrierID || carrier.Owner != r.Plan.Owner || carrier.State != "closed" {
		return errors.New("NETWORK_CAPTURE_CARRIER_RETIRE_UNCONFIRMED")
	}
	if _, err := s.n.retireCaptureCarrier(ctx, r.WorkspaceID, r.CarrierID, r.EngineInstance != s.config.EngineInstance); err != nil {
		return err
	}
	return s.n.closeCaptureCarrierRoute(ctx, carrier)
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
	r, _, err = s.record(ctx, workspace, r.Plan.Owner.CaptureID)
	if err != nil {
		return err
	}
	r, err = s.status(ctx, r)
	if err != nil {
		return err
	}
	if r.EventAfter != r.EventHigh {
		r, err = s.drain(ctx, r)
		if err != nil {
			return err
		}
	}
	if err = s.running(ctx, r); err != nil {
		return err
	}
	_, err = s.guards(ctx, r, false)
	return err
}

func (s *HarmonyCaptureService) running(ctx context.Context, r harmonyCaptureRecord) error {
	if r.Closing || r.Closed || r.Pending || r.StopRequestID != "" || r.ErrorCode != "" || r.Result.State != "active" || !r.Result.AppScopeApplied || r.Result.Permission != "granted" || r.Result.Operation.Kind != "start" || r.Result.Operation.State != "completed" || r.EventAfter != r.EventHigh {
		return errors.New("HARMONY_CAPTURE_NOT_RUNNING")
	}
	return s.n.captureCarrierReady(ctx, r.CarrierID)
}

// Startup reads only original native operations. The old host generation is
// known dead, but that does not prove remote TUN/route retirement; fence it.
func (s *HarmonyCaptureService) RecoverReadOnly(ctx context.Context) error {
	rows, err := s.n.DB.List(ctx, "harmony_capture_owner", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var o harmonyCaptureOwner
		if err = contracts.DecodeJSON(raw, &o); err != nil {
			return err
		}
		if o.CaptureID == "" {
			continue
		}
		r, _, err := s.record(ctx, o.WorkspaceID, o.CaptureID)
		if err != nil {
			return err
		}
		if r.Device.DeviceID != o.DeviceID {
			return errors.New("HARMONY_CAPTURE_STORED_OWNER_MISMATCH")
		}
		_, readErr := s.status(ctx, r)
		gap := harmonyCaptureEvent(r)
		gap["reason"] = "harmony_capture_host_interrupted"
		r.ErrorCode = "HARMONY_CAPTURE_HOST_INTERRUPTED"
		// The original remote read may fail on an offline device. Persist the
		// per-device fence and keep unrelated devices/Engine startup usable.
		if readErr != nil {
			gap["nativeReadError"] = readErr.Error()
		}
		latest, _, loadErr := s.record(ctx, o.WorkspaceID, o.CaptureID)
		if loadErr != nil {
			return loadErr
		}
		latest.ErrorCode = r.ErrorCode
		if err = s.save(ctx, latest, "", gap); err != nil {
			return err
		}
	}
	return nil
}
