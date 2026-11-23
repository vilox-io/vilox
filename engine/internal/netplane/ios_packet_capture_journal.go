package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// Drain an observed finite native watermark. These journal events describe
// platform resources; actual HTTP bodies are produced only by host ingress.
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
		if err == nil {
			err = validateCapturePage(q, page)
		}
		if err != nil {
			gap := iosPacketCaptureEvent(r)
			gap["reason"] = "ios_packet_native_journal_unconfirmed"
			r.ErrorCode = "IOS_PACKET_CAPTURE_JOURNAL_UNCONFIRMED"
			persist, cancel := capturePersistence(ctx)
			persistErr := s.n.DB.Batch(persist, []store.Doc{{Kind: "ios_packet_capture", ID: r.Plan.Owner.CaptureID, Workspace: r.WorkspaceID, Expected: &revision, Value: r}}, "network.capture_gap", r.BindingID, gap)
			cancel()
			return r, errors.Join(err, persistErr)
		}
		high, _ := captureSequence(page.EventHighWatermark)
		previous, _ := captureSequence(r.EventHigh)
		// Prepared/awaiting-consent captures have no packet producers yet, but
		// their lifecycle journal remains live. Only a closed source fixes its
		// final watermark; a foreground consent may append before this read.
		if high < previous || r.Result.State == "closed" && r.Result.ProducersRetired && page.EventHighWatermark != r.Result.EventHighWatermark {
			return r, errors.New("IOS_PACKET_CAPTURE_FINAL_EVENT_HIGH_CHANGED")
		}
		persist, cancel := capturePersistence(ctx)
		docs := make([]store.Doc, 0, len(page.Events)+1)
		var gap map[string]any
		for _, event := range page.Events {
			docs = append(docs, store.Doc{Kind: "ios_packet_capture_event", ID: r.Plan.Owner.CaptureID + ":" + event.Sequence, Workspace: r.WorkspaceID, CreateOnly: true, Value: event})
			if gap == nil && iosPacketNativeGap(event.EventJson) {
				gap = iosPacketCaptureEvent(r)
				gap["reason"] = "ios_packet_native_capture_unconfirmed"
				gap["nativeEventSequence"] = event.Sequence
				gap["sha256"] = event.Sha256
			}
		}
		r.EventAfter, r.EventHigh = page.NextAfter, page.EventHighWatermark
		docs = append(docs, store.Doc{Kind: "ios_packet_capture", ID: r.Plan.Owner.CaptureID, Workspace: r.WorkspaceID, Expected: &revision, Value: r})
		kind, data := "network.ios_packet_capture_events", iosPacketCaptureEvent(r)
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

func iosPacketNativeGap(raw string) bool {
	var event struct {
		Sequence int64  `json:"sequence"`
		At       string `json:"at"`
		Kind     string `json:"kind"`
		Detail   string `json:"detail"`
	}
	if json.Unmarshal([]byte(raw), &event) != nil || event.Sequence < 1 || event.At == "" {
		return true
	}
	switch event.Kind {
	case "prepared", "operation_admitted", "foreground_handoff_claimed", "system_consent_requested", "system_consent_observed", "os_start_requested", "os_connected_observed", "provider_started", "carrier_authenticated", "packet_pumps_started", "os_stop_requested", "generation_effects_fenced", "packet_producers_retired", "session_configuration_permission_reused", "unacquired_configuration_baseline_observed", "runtime_stopped_configuration_retained_inactive", "source_generation_fenced", "source_retirement_observed", "approved_configuration_policy_update_requested", "approved_configuration_policy_observed", "configuration_save_callback_observed":
		return false
	default:
		return true
	}
}

func (s *IOSPacketCaptureService) Close(ctx context.Context, workspace, id string) error {
	if err := s.retireCapture(ctx, workspace, id); err != nil {
		return err
	}
	r, _, err := s.record(ctx, workspace, id)
	if err != nil {
		return err
	}
	// The retired source no longer owns capture admission. Its exact orphan
	// route remains this Session's independent cleanup obligation.
	if err = s.closeRetiredCaptureRoute(ctx, r); err != nil {
		return err
	}
	return s.n.publishIOSPacketRuntimeFacts(ctx, r, false)
}

// Retire only the native capture, its finite journal, and joined host packet
// producers. Preparation closure does not own the Session's remote route.
func (s *IOSPacketCaptureService) retireCapture(ctx context.Context, workspace, id string) error {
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

	if !r.Closing {
		r.Closing = true
		if err = s.save(ctx, r, "network.ios_packet_capture_closing", nil); err != nil {
			admissionUnlock()
			return err
		}
	}
	admissionUnlock()
	if r.SourceRetirement != nil && !iosPacketSourceRetirementComplete(r) {
		var handled bool
		r, handled, err = s.resumeReleasedSourceRetirement(ctx, r)
		if err != nil {
			return fmt.Errorf("%w: resume capture=%s session=%s request=%s", err, r.Plan.Owner.CaptureID, r.Plan.Owner.NetworkSessionID, r.SourceRetirement.RequestID)
		}
		if handled && !iosPacketSourceRetirementComplete(r) {
			return errors.New("IOS_PACKET_SOURCE_RETIREMENT_UNCONFIRMED")
		}
	}
	settle := func(bound context.Context) error {
		var settleErr error
		r, settleErr = s.settleNativeCapture(bound, r)
		return settleErr
	}
	hostDone := make(chan error, 1)
	carrierID, interrupted := r.CarrierID, r.EngineInstance != s.config.EngineInstance
	go func() {
		if carrierID == "" {
			hostDone <- nil
			return
		}
		_, hostErr := s.n.retireCaptureCarrier(ctx, workspace, carrierID, interrupted)
		hostDone <- hostErr
	}()
	err = settle(ctx)
	hostErr := <-hostDone
	if err != nil || hostErr != nil {
		return fmt.Errorf("%w: retire capture=%s session=%s", errors.Join(err, hostErr), r.Plan.Owner.CaptureID, r.Plan.Owner.NetworkSessionID)
	}
	return s.retireCaptureSlot(ctx, r)
}

func (s *IOSPacketCaptureService) settleNativeCapture(ctx context.Context, r iosPacketCaptureRecord) (iosPacketCaptureRecord, error) {
	if r.SourceRetirement != nil {
		if !iosPacketSourceRetirementComplete(r) {
			return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_UNCONFIRMED")
		}
		return r, nil
	}
	if iosPacketPreflightNotAdmitted(r) {
		// A fully closed original Agent-control admission chain is an independent source
		// terminal fact. It needs no response from that now absent endpoint and
		// does not settle the original observation or its unknown App effects.
		_, _, closed, err := s.controlSourceClosed(ctx, r)
		if err != nil || closed {
			return r, err
		}
	}
	var err error
	r, err = s.settleObservation(ctx, r)
	if err != nil {
		return r, err
	}
	if r.LastRequestID != "" {
		r, err = s.status(ctx, r)
		var notDispatched *providers.IOSAgentStopNotDispatched
		if r.Pending && r.LastKind == "stop" && r.StopRequestID == r.LastRequestID && errors.As(err, &notDispatched) {
			observer, observeErr := s.observationDevice(ctx, r)
			if observeErr != nil {
				return r, observeErr
			}
			stop := contracts.NativeNetworkCaptureStopRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: r.StopRequestID, PlanHash: r.Plan.PlanHash, TimeoutMs: r.StopTimeoutMs}
			result, stopErr := s.config.Adapter.NetworkCaptureStop(ctx, observer, r.Plan, stop)
			r, err = s.receive(ctx, r, result, stopErr)
		}
		if err != nil {
			return r, err
		}
		if r.Plan.PlanHash == "" {
			return r, errors.New("IOS_PACKET_CAPTURE_RECONCILIATION_REQUIRED")
		}

		if r.StopRequestID == "" {
			// Another pending operation can block the first Stop admission.
			// An already admitted Stop was observed above; its running receipt
			// is retirement still unconfirmed, not permission to dispatch again.
			if r.Pending {
				if r.LastKind == "consent" && r.Result.SystemConsent != nil && r.Result.SystemConsent.State == "pending" {
					return r, errors.New("IOS_PACKET_CAPTURE_SYSTEM_CONSENT_PENDING")
				}
				return r, errors.New("IOS_PACKET_CAPTURE_RECONCILIATION_REQUIRED")
			}
			r, err = s.mutate(ctx, r, "stop", store.ID("capture_stop"))
			if err != nil {
				return r, err
			}
		}
		if r.StopRequestID != "" && r.Pending &&
			r.LastKind == "stop" && r.LastRequestID == r.StopRequestID && r.ErrorCode == "" && r.Result.Error == "" &&
			r.Result.Operation.RequestID == r.StopRequestID && r.Result.Operation.Kind == "stop" && r.Result.Operation.State == "running" &&
			(r.Result.State == "stopping" || r.Result.State == "retiring") {
			// The original Stop was dispatched once. Observe its journal-driven
			// settlement in the Agent journal using this same remaining caller deadline;
			// no actor handler, new request ID or repeated mutation participates.
			r, err = s.captureStatus(ctx, r, true)
			if err != nil {
				return r, err
			}
		}
		if r.Pending || r.Result.State != "closed" || !r.Result.TunClosed || !r.Result.ProducersRetired || (r.Result.Operation.RequestID != r.StopRequestID || r.Result.Operation.Kind != "stop" || r.Result.Operation.State != "completed") {
			return r, errors.New("IOS_PACKET_CAPTURE_STOP_UNCONFIRMED")
		}
		proof := r.Result.AdmissionProof
		if proof == nil || proof.Generation != r.Plan.Owner.Generation || proof.PlanHash != r.Plan.PlanHash || proof.StopRequestID != r.StopRequestID || (proof.Basis != "fenced_before_admission" && proof.Basis != "admitted_producers_drained") {
			return r, errors.New("IOS_PACKET_CAPTURE_STOP_UNCONFIRMED")
		}
		facts := r.Result.IosPacketTunnel
		if facts == nil || r.Plan.IOSPacketTunnelPlan == nil || facts.PacketPumpState != "retired" || facts.CarrierState != "closed" || facts.OSStatusObservedAt == "" || facts.ConfigurationObservedAt == "" || !((facts.SystemVPNStatus == "disconnected" && facts.ConfigurationPresence == "present") || (facts.SystemVPNStatus == "invalid" && facts.ConfigurationPresence == "absent")) {
			return r, errors.New("IOS_PACKET_CAPTURE_STOP_UNCONFIRMED")
		}
		lease := facts.ConfigurationLease
		if lease.LeaseID != r.Plan.Owner.NetworkSessionID || lease.NetworkSessionID != r.Plan.Owner.NetworkSessionID || lease.ConfigurationID != r.Plan.IOSPacketTunnelPlan.SourceIdentity.ConfigurationID || lease.BaselineHash != r.Plan.IOSPacketTunnelPlan.ConfigurationBaselineHash || lease.ObservedAt == "" || lease.ConfigurationHash == "" || lease.State != "retained-inactive" && lease.State != "not-acquired" {
			return r, errors.New("IOS_PACKET_CAPTURE_CONFIGURATION_LEASE_UNCONFIRMED")
		}
		if lease.State == "retained-inactive" && (facts.SystemVPNStatus != "disconnected" || facts.ConfigurationPresence != "present") {
			return r, errors.New("IOS_PACKET_CAPTURE_CONFIGURATION_LEASE_UNCONFIRMED")
		}
		if lease.State == "not-acquired" && lease.ConfigurationHash != r.Plan.IOSPacketTunnelPlan.ConfigurationBaselineHash {
			return r, errors.New("IOS_PACKET_CAPTURE_CONFIGURATION_LEASE_UNCONFIRMED")
		}
		if r.EventAfter != r.EventHigh {
			r, err = s.drain(ctx, r)
			if err != nil {
				return r, err
			}
		}
		if r.EventAfter != r.EventHigh || r.EventHigh != r.Result.EventHighWatermark {
			return r, errors.New("IOS_PACKET_CAPTURE_JOURNAL_UNCONFIRMED")
		}
	}
	return r, nil
}

func iosPacketPreflightNotAdmitted(r iosPacketCaptureRecord) bool {
	return !r.RootAdmitted && r.Plan.PlanHash == "" && r.Plan.IOSPacketTunnelPlan == nil && r.LastRequestID == "" &&
		r.LastKind == "" && !r.Pending && r.StopRequestID == "" && r.CarrierID == ""
}

func (s *IOSPacketCaptureService) checkPreflightConfigurationNotAdmitted(ctx context.Context, r iosPacketCaptureRecord) error {
	if !iosPacketPreflightNotAdmitted(r) {
		return errors.New("IOS_PACKET_CAPTURE_PREFLIGHT_ADMISSION_CHANGED")
	}
	// Their only creation joins RootAdmitted in the native Prepare capture CAS.
	// retireCaptureSlot guards that capture revision and the device owner: an
	// earlier admission invalidates retirement; earlier retirement invalidates
	// admission's owner guard. Another capture cannot admit before owner release.
	// Store read-only revision guards require existing rows, not revision zero.
	for _, key := range []struct{ kind, id string }{
		{"ios_packet_configuration_lease", r.Plan.Owner.NetworkSessionID},
		{"closure", r.Plan.Owner.NetworkSessionID + ":ios-packet-configuration"},
	} {
		var value json.RawMessage
		_, err := s.n.DB.GetInWorkspace(ctx, key.kind, key.id, r.WorkspaceID, &value)
		if !errors.Is(err, store.ErrNotFound) {
			if err != nil {
				return err
			}
			return errors.New("IOS_PACKET_CAPTURE_PREFLIGHT_CONFIGURATION_ADMITTED")
		}
	}
	return nil
}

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
	binding := prep.CandidateDevice.IosAgentControl
	if binding.ControlPreparationID != prep.PreparationID || binding.BootstrapSHA256 != r.Device.IosAgentControl.BootstrapSHA256 || captureHash(binding.SourceIdentity) != captureHash(r.Device.IosAgentControl.SourceIdentity) {
		return nil, nil, false, errors.New("IOS_AGENT_CONTROL_SOURCE_IDENTITY_CHANGED")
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
		var closed contracts.ResourceClosure
		cr, e := s.n.DB.GetInWorkspace(ctx, "closure", resource.ResourceID, r.WorkspaceID, &closed)
		if e != nil || captureHash(closed) != captureHash(resource) {
			return nil, nil, false, errors.Join(e, errors.New("IOS_AGENT_CONTROL_SOURCE_UNCONFIRMED"))
		}
		proofs = append(proofs, closed.ProofRef)
		docs = append(docs, store.Doc{Kind: "closure", ID: closed.ResourceID, Workspace: r.WorkspaceID, Expected: &cr, ReadOnly: true})
	}
	if len(proofs) != 1 {
		return nil, nil, false, errors.New("IOS_AGENT_CONTROL_SOURCE_UNCONFIRMED")
	}
	return docs, proofs, true, nil
}

// Publish only retirement of the exact capture source and its joined host
// packet producers. A separate route's pending cleanup cannot retain the whole
// device's capture slot, and closing it later cannot clear a subsequent owner.
func (s *IOSPacketCaptureService) retireCaptureSlot(ctx context.Context, r iosPacketCaptureRecord) error {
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

	if captureHash(current) != captureHash(r) {
		return store.ErrConflict
	}
	var resource contracts.ResourceClosure
	cr, err := s.n.DB.GetInWorkspace(persist, "closure", iosPacketCaptureResource(r).ResourceID, workspace, &resource)
	want := iosPacketCaptureResource(r)
	if err != nil || resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope || resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata) {
		return errors.New("IOS_PACKET_CAPTURE_CLOSURE_OWNER_CHANGED")
	}
	var owner iosPacketCaptureOwner
	or, err := s.n.DB.Get(persist, "ios_packet_capture_owner", r.Device.DeviceID, &owner)
	if err != nil || owner.CaptureID != id || owner.WorkspaceID != workspace || owner.DeviceID != r.Device.DeviceID {
		return errors.New("IOS_PACKET_CAPTURE_DEVICE_OWNER_CHANGED")
	}
	proofs := []string{}
	docs := []store.Doc{}
	basis := "native-capture-retired"
	if iosPacketPreflightNotAdmitted(r) {
		configurationDocs, configurationProofs, err := s.preflightConfigurationRetirementDocs(persist, r)
		if err != nil {
			return err
		}
		docs = append(docs, configurationDocs...)
		proofs = append(proofs, configurationProofs...)
		sourceGuards, sourceProofs, sourceClosed, err := s.controlSourceClosed(persist, r)
		if err != nil {
			return err
		}
		if sourceClosed {
			docs = append(docs, sourceGuards...)
			proofs = append(proofs, sourceProofs...)
			basis = "preflight-not-admitted-source-closed"
		} else if iosPacketForegroundQuiescent(r) {
			basis = "preflight-not-admitted-control-quiescent"
		} else {
			return errors.New("IOS_PACKET_CAPTURE_ROUTING_UNSETTLED")
		}
	}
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
	r.Closed, r.ProofRef = true, "ios-packet-vpn-retired:"+id+":"+captureHash([]any{r.Plan.Owner, r.Plan.PlanHash, r.Result, r.EventAfter, r.SourceRetirement, proofs})
	if iosPacketPreflightNotAdmitted(r) {
		r.ProofRef = "ios-packet-preflight-retired:" + id + ":" + captureHash([]any{basis, r.Plan.Owner, r.ObservationRequestID, r.ObservationResult, r.ObservationPending, r.ErrorCode, proofs})
		resource.Reason = "native capture/configuration mutation not admitted; original foreground and observation outcomes remain unchanged"
	}
	owner.CaptureID, owner.WorkspaceID = "", ""
	resource.Status, resource.ProofRef = "closed", r.ProofRef
	data := iosPacketCaptureEvent(r)
	data["captureSourceRetired"], data["proofRef"] = true, r.ProofRef
	data["platformProofRefs"], data["nativeAdmitted"] = proofs, r.LastRequestID != ""
	data["retirementBasis"] = basis
	docs = append(docs, store.Doc{Kind: "ios_packet_capture", ID: id, Workspace: workspace, Expected: &revision, Value: r}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Expected: &cr, Value: resource}, store.Doc{Kind: "ios_packet_capture_owner", ID: r.Device.DeviceID, Expected: &or, Value: owner})
	if r.RootAdmitted {
		rootDocs, e := s.n.retireCaptureRootDocs(persist, workspace, id, r.Plan.Owner.Generation)
		if e != nil {
			return e
		}
		docs = append(docs, rootDocs...)
	}
	return s.n.DB.Batch(persist, docs, "network.ios_packet_capture_retired", r.BindingID, data)
}

// A preflight can durably create the configuration lease and then be
// interrupted before the native plan is published. The lease is still a real
// effect. Retire it only when the same device observation proves the VPN is
// inactive and the persistent profile is either still present or absent. The
// profile is intentionally retained; this closes the per-session effect.
func (s *IOSPacketCaptureService) preflightConfigurationRetirementDocs(ctx context.Context, r iosPacketCaptureRecord) ([]store.Doc, []string, error) {
	lease, leaseRevision, err := s.leaseRecord(ctx, r.WorkspaceID, r.Plan.Owner.NetworkSessionID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	// This lease belongs to the whole NetworkSession. A later capture that
	// fails before publishing a plan must not close a lease already used by an
	// earlier capture, because that lease owns the first configuration baseline.
	if lease.LastCaptureID != r.Plan.Owner.CaptureID {
		return nil, nil, nil
	}
	resource := iosPacketLeaseResource(lease)
	resourceRevision, err := s.n.DB.GetInWorkspace(ctx, "closure", resource.ResourceID, r.WorkspaceID, &resource)
	if err != nil {
		return nil, nil, err
	}
	if lease.Closed {
		if lease.ProofRef == "" || resource.Status != "closed" || resource.ProofRef != lease.ProofRef {
			return nil, nil, errors.New("IOS_PACKET_PREFLIGHT_CONFIGURATION_EVIDENCE_UNCONFIRMED")
		}
		return nil, []string{lease.ProofRef}, nil
	}
	facts := r.ObservationResult.IosPacketTunnel
	if r.ObservationRequestID == "" || facts == nil ||
		(lease.SessionID != r.Plan.Owner.NetworkSessionID || lease.WorkspaceID != r.WorkspaceID ||
			lease.PrincipalID != r.PrincipalID || lease.Device.DeviceID != r.Device.DeviceID ||
			lease.Device.PlatformIdentityRef != r.Device.PlatformIdentityRef ||
			captureHash(lease.SourceIdentity) != captureHash(facts.SourceIdentity)) ||
		facts.SystemVPNStatus != "disconnected" && facts.SystemVPNStatus != "invalid" ||
		facts.ConfigurationPresence != "present" && facts.ConfigurationPresence != "absent" ||
		facts.OSStatusObservedAt == "" || facts.ConfigurationObservedAt == "" ||
		facts.ConfigurationBaselineHash != lease.BaselineHash ||
		facts.PersistentConfigurationHash != lease.PersistentConfigurationHash ||
		lease.BaselineHash != iosAbsentConfigurationHash && lease.BaselineHash != lease.PersistentConfigurationHash {
		return nil, nil, errors.New("IOS_PACKET_PREFLIGHT_CONFIGURATION_CUT_UNCONFIRMED")
	}
	lease.Closed = true
	lease.ProofRef = "ios-packet-preflight-configuration-inactive:" + r.Plan.Owner.NetworkSessionID + ":" + captureHash([]any{r.ObservationRequestID, facts})
	resource.Status, resource.ProofRef = "closed", lease.ProofRef
	return []store.Doc{
		{Kind: "ios_packet_configuration_lease", ID: lease.SessionID, Workspace: lease.WorkspaceID, Expected: &leaseRevision, Value: lease},
		{Kind: "closure", ID: resource.ResourceID, Workspace: lease.WorkspaceID, Expected: &resourceRevision, Value: resource},
	}, []string{lease.ProofRef}, nil
}

func (s *IOSPacketCaptureService) closeRetiredCaptureRoute(ctx context.Context, r iosPacketCaptureRecord) error {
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

func (s *IOSPacketCaptureService) attemptRecord(ctx context.Context, workspace, bindingID, attemptID string) (iosPacketCaptureRecord, error) {
	var index struct {
		CaptureID string `json:"captureId"`
		BindingID string `json:"bindingId"`
		RunID     string `json:"runId"`
	}
	if _, err := s.n.DB.GetInWorkspace(ctx, "ios_packet_attempt_capture", attemptID, workspace, &index); err != nil {
		return iosPacketCaptureRecord{}, err
	}
	r, _, err := s.record(ctx, workspace, index.CaptureID)
	if err == nil && (r.AttemptID != attemptID || r.BindingID != bindingID || index.BindingID != bindingID || r.RunID != index.RunID) {
		err = errors.New("IOS_PACKET_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	return r, err
}

func (s *IOSPacketCaptureService) SyncAttempt(ctx context.Context, workspace, bindingID string) error {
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

func (s *IOSPacketCaptureService) running(ctx context.Context, r iosPacketCaptureRecord) error {
	if r.Closing || r.Closed || r.Pending || r.StopRequestID != "" || r.ErrorCode != "" || r.Result.State != "active" || r.Result.AppScopeApplied || len(r.Result.ActualApps) != 0 || r.Result.IosPacketTunnel == nil || r.Result.IosPacketTunnel.PacketPumpState != "running" || r.Result.IosPacketTunnel.CarrierState != "authenticated" || r.Result.IosPacketTunnel.ProviderRunID == "" || r.Result.Permission != "granted" || r.Result.Operation.Kind != "start" || r.Result.Operation.State != "completed" || r.EventAfter != r.EventHigh {
		return errors.New("IOS_PACKET_CAPTURE_NOT_RUNNING")
	}
	return s.n.captureCarrierReady(ctx, r.CarrierID)
}

// Startup reads only original native operations. The old host generation is
// known dead, but that does not prove remote TUN/route retirement; fence it.
func (s *IOSPacketCaptureService) RecoverReadOnly(ctx context.Context) error {
	rows, err := s.n.DB.List(ctx, "ios_packet_capture_owner", "")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var o iosPacketCaptureOwner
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
			return errors.New("IOS_PACKET_CAPTURE_STORED_OWNER_MISMATCH")
		}
		_, readErr := s.status(ctx, r)
		gap := iosPacketCaptureEvent(r)
		gap["reason"] = "ios_packet_capture_host_interrupted"
		r.ErrorCode = "IOS_PACKET_CAPTURE_HOST_INTERRUPTED"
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
