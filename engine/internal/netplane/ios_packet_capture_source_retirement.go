package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// This lifecycle owns the independent PacketTunnel generation. The original
// consent/Stop result and pending state remain historical facts, never receipts
// for this operation. A current Runner is only its explicitly verified carrier.
type iosPacketSourceRetirement struct {
	FenceControllerPreparationID string                                           `json:"fenceControllerPreparationId"`
	RequestID                    string                                           `json:"requestId"`
	CloseRequestID               string                                           `json:"closeRequestId"`
	FenceRequestID               string                                           `json:"fenceRequestId"`
	Input                        contracts.NetworkCaptureSourceTerminationRequest `json:"input"`
	Hold                         contracts.Hold                                   `json:"hold"`
	FenceController              contracts.Device                                 `json:"fenceController"`
	OriginalControlState         string                                           `json:"originalControlState"`
	ControlProofRefs             []string                                         `json:"controlProofRefs"`
	FenceDispatched              bool                                             `json:"fenceDispatched"`
	Fence                        *contracts.NativeIOSPacketSourceFenceResult      `json:"fence,omitempty"`
	FenceProofRef                string                                           `json:"fenceProofRef,omitempty"`
	RetirementDispatched         bool                                             `json:"retirementDispatched"`
	RetirementController         *contracts.Device                                `json:"retirementController,omitempty"`
	Proof                        *contracts.IOSPacketSourceRetirementProof        `json:"proof,omitempty"`
	Result                       *contracts.NativeNetworkCaptureResult            `json:"result,omitempty"`
	EvidenceGap                  string                                           `json:"evidenceGap,omitempty"`
	EventAfter                   string                                           `json:"eventAfter"`
	EventHigh                    string                                           `json:"eventHigh"`
}

// Verify the persistent Agent/extension/configuration epoch, not equality of
// replaceable Runner preparation IDs. This is read-only and never opens input.
func (s *IOSPacketCaptureService) sourceController(ctx context.Context, r iosPacketCaptureRecord) (contracts.Device, string, []store.Doc, error) {
	return s.boundSourceController(ctx, r, false)
}

func (s *IOSPacketCaptureService) boundSourceController(ctx context.Context, r iosPacketCaptureRecord, restoringConfiguration bool) (contracts.Device, string, []store.Doc, error) {
	var current contracts.Device
	_, err := s.n.DB.Get(ctx, "device", r.Device.DeviceID, &current)
	if err != nil {
		return current, "", nil, err
	}
	if current.Platform != "ios" || current.Kind != "physical" || current.DeviceID != r.Device.DeviceID ||
		current.PlatformIdentityRef != r.Device.PlatformIdentityRef || current.IosAgentControl.ControlPreparationID == "" || current.IosAgentControl.State != "ready" || current.Presence.Status != "present" || r.Plan.IOSPacketTunnelPlan == nil {
		return current, "", nil, errors.New("IOS_PACKET_SOURCE_CONTROLLER_MISMATCH")
	}
	var original, carrier contracts.PreparationRecord
	or, err := s.n.DB.GetInWorkspace(ctx, "preparation", r.Plan.Owner.PreparationID, r.WorkspaceID, &original)
	if err != nil {
		return current, "", nil, err
	}
	cr, err := s.n.DB.GetInWorkspace(ctx, "preparation", current.IosAgentControl.ControlPreparationID, r.WorkspaceID, &carrier)
	if err != nil {
		return current, "", nil, err
	}
	// Preparing new work still requires a completed controller. Its own live
	// admission can finish a configuration return while control is closing.
	closingForRestore := restoringConfiguration && carrier.State == "closing" &&
		carrier.PreparationID == original.PreparationID && carrier.Kind == "agent_control" &&
		providers.Parameter(carrier, "networkSessionId") == r.Plan.Owner.NetworkSessionID &&
		sameIOSAgentControl(carrier.CandidateDevice, current) &&
		slices.ContainsFunc(carrier.Resources, func(resource contracts.ResourceClosure) bool {
			return resource.ResourceID == carrier.PreparationID+":ios_agent_control" && resource.Kind == "ios_agent_control" && resource.Status == "pending"
		})
	if (carrier.State != "completed" && !closingForRestore) || original.DeviceID != current.DeviceID || carrier.DeviceID != current.DeviceID {
		return current, "", nil, errors.New("IOS_PACKET_SOURCE_CONTROLLER_NOT_READY")
	}
	configured := carrier
	var configuredGuards []store.Doc
	if !closingForRestore {
		configured, configuredGuards, err = s.n.captureNativeSource(ctx, r.WorkspaceID, current)
		if err != nil {
			return current, "", nil, err
		}
	}
	provider, ok := s.config.Adapter.(providers.NetworkCaptureSourceProvider)
	if !ok {
		return current, "", nil, errors.New("IOS_PACKET_CAPTURE_SOURCE_IDENTITY_UNAVAILABLE")
	}
	// Once the original source is durably fenced, its retirement is bound to the
	// persisted capture record and fence request. An Agent upgrade changes the
	// delivery identity while leaving that current retirement obligation intact.
	// An unfenced capture still requires the exact original delivery.
	if r.SourceRetirement == nil || !r.SourceRetirement.FenceDispatched {
		identity, err := provider.VerifyNetworkCaptureSource(ctx, current, carrier, original)
		if err != nil {
			return current, "", nil, err
		}
		if identity.IOSPacketTunnel == nil || captureHash(*identity.IOSPacketTunnel) != captureHash(r.Plan.IOSPacketTunnelPlan.SourceIdentity) {
			return current, "", nil, errors.New("IOS_PACKET_CAPTURE_SOURCE_IDENTITY_CHANGED")
		}
	}
	docs := []store.Doc{{Kind: "preparation", ID: original.PreparationID, Workspace: r.WorkspaceID, Expected: &or, ReadOnly: true}}
	if carrier.PreparationID != original.PreparationID {
		docs = append(docs, store.Doc{Kind: "preparation", ID: carrier.PreparationID, Workspace: r.WorkspaceID, Expected: &cr, ReadOnly: true})
	}
	docs = append(docs, configuredGuards...)
	return current, configured.PreparationID, docs, nil
}

func (s *IOSPacketCaptureService) updateSourceRetirement(ctx context.Context, r iosPacketCaptureRecord, guards []store.Doc, mutate func(*iosPacketCaptureRecord) error, gap ...map[string]any) (iosPacketCaptureRecord, error) {
	unlock := s.lock(r.Plan.Owner.CaptureID)
	defer unlock()
	current, revision, err := s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if err != nil {
		return current, err
	}
	if current.Closed || current.SourceRetirement == nil || r.SourceRetirement == nil || current.SourceRetirement.RequestID != r.SourceRetirement.RequestID {
		return current, errors.New("IOS_PACKET_SOURCE_RETIREMENT_OWNER_CHANGED")
	}
	if err = mutate(&current); err != nil {
		return current, err
	}
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	docs := append(guards, store.Doc{Kind: "ios_packet_capture", ID: current.Plan.Owner.CaptureID, Workspace: current.WorkspaceID, Expected: &revision, Value: current})
	event, data := "network.ios_packet_source_retirement_observed", iosPacketCaptureEvent(current)
	if len(gap) != 0 && gap[0] != nil {
		event, data = "network.capture_gap", gap[0]
	}
	return current, s.n.DB.Batch(persist, docs, event, current.BindingID, data)
}

func (n *Netplane) closeIOSPacketSessionSource(ctx context.Context, p authz.Principal, session Session, requestID string, input contracts.NetworkCaptureSourceTerminationRequest, hold contracts.Hold) error {
	if err := p.Require("control.manual", session.WorkspaceID, true); err != nil {
		return err
	}
	if n.IOSPacketCapture == nil || n.FenceCaptureSource == nil || !isIOSPacketCapture(session) || sessionPrincipal(session) != p.ID || requestID == "" || input.ControllerArtifact != "" || input.ControllerTestArtifact != "" {
		return errors.New("NETWORK_CAPTURE_SOURCE_UNSUPPORTED")
	}
	if hold.HoldID != "" {
		if session.Owner.Kind != "run" || session.Owner.RunID != hold.OwnerID || hold.OwnerKind != "run" || hold.DeviceID != session.DeviceID || hold.WorkspaceID != session.WorkspaceID {
			return errors.New("NETWORK_SESSION_OWNER_CHANGED")
		}
	} else if session.Owner.Kind != "manual" {
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	rows, err := n.DB.List(ctx, "ios_packet_capture", session.WorkspaceID)
	if err != nil {
		return err
	}
	var selected []iosPacketCaptureRecord
	for _, raw := range rows {
		var r iosPacketCaptureRecord
		if err = contracts.DecodeJSON(raw, &r); err != nil {
			return err
		}
		if r.Plan.Owner.NetworkSessionID != session.SessionID || r.Plan.Owner.PreparationID != input.PreparationID {
			continue
		}
		if r.Device.DeviceID != session.DeviceID || r.PrincipalID != p.ID || r.Device.IosAgentControl.ControlPreparationID != input.PreparationID || r.Device.IosAgentControl.BootstrapSHA256 != input.IosAgentControlBootstrapSHA256 {
			return errors.New("IOS_PACKET_SOURCE_OWNER_CHANGED")
		}
		if r.AttemptID != "" && (hold.HoldID == "" || r.RunID != hold.OwnerID) {
			return errors.New("IOS_PACKET_SOURCE_OWNER_CHANGED")
		}
		if !r.Closed || r.SourceRetirement != nil {
			selected = append(selected, r)
		}
	}
	if len(selected) == 0 {
		return errors.New("IOS_PACKET_SOURCE_OWNER_REQUIRED")
	}
	slices.SortFunc(selected, func(a, b iosPacketCaptureRecord) int {
		if a.Plan.Owner.CaptureID < b.Plan.Owner.CaptureID {
			return -1
		}
		if a.Plan.Owner.CaptureID > b.Plan.Owner.CaptureID {
			return 1
		}
		return 0
	})
	for _, r := range selected {
		if err = n.IOSPacketCapture.retireSource(ctx, session, r, requestID, input, hold); err != nil {
			return err
		}
	}
	if hold.HoldID != "" {
		_, err = n.CloseRun(ctx, session.WorkspaceID, session.SessionID, hold.DeviceID, hold.OwnerID)
		return err
	}
	return n.CloseSession(ctx, session.WorkspaceID, session.SessionID)
}

func (s *IOSPacketCaptureService) admitSourceRetirement(ctx context.Context, session Session, r iosPacketCaptureRecord, requestID string, input contracts.NetworkCaptureSourceTerminationRequest, hold contracts.Hold) (iosPacketCaptureRecord, error) {
	current, nativeController, docs, err := s.sourceController(ctx, r)
	if err != nil {
		return r, err
	}
	if current.HoldID != hold.HoldID || current.ActiveInputID != "" {
		return r, errors.New("DEVICE_BUSY")
	}
	// This source has an Agent-control owner, not a Runner execution slot.
	// The Session closing CAS below fences Host admission; the native source
	// fence seals the exact generation before any independent stop effect.
	state, proofs := "current_quiescent", []string{}
	if nativeController != r.Plan.Owner.PreparationID {
		closedDocs, closedProofs, closed, closeErr := s.controlSourceClosed(ctx, r)
		if closeErr != nil {
			return r, closeErr
		}
		if !closed {
			return r, errors.New("IOS_PACKET_ORIGINAL_CONTROL_SOURCE_NOT_CLOSED")
		}
		docs = append(docs, closedDocs...)
		proofs, state = closedProofs, "closed"
	}
	unlock := s.lock(r.Plan.Owner.CaptureID)
	defer unlock()
	fresh, revision, err := s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if err != nil {
		return fresh, err
	}
	if captureHash(fresh) != captureHash(r) || fresh.SourceRetirement != nil || fresh.Closed || fresh.Plan.PlanHash == "" || !fresh.RootAdmitted {
		return fresh, errors.New("IOS_PACKET_SOURCE_OWNER_CHANGED")
	}
	guards, err := s.guards(ctx, fresh, true)
	if err != nil {
		return fresh, err
	}
	// Publish the Session fence first. retireSource fences the device lane
	// through Authority before admitting the native generation fence.
	var owned Session
	sr, err := s.n.DB.GetInWorkspace(ctx, "network_session", session.SessionID, session.WorkspaceID, &owned)
	if err != nil {
		return fresh, err
	}
	if sessionPrincipal(owned) != fresh.PrincipalID || owned.Owner != session.Owner {
		return fresh, errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	owned.State, owned.Capture.State = "unresolved", "closing"
	for i := range guards {
		if guards[i].Kind == "network_session" {
			guards[i] = store.Doc{Kind: "network_session", ID: owned.SessionID, Workspace: owned.WorkspaceID, Expected: &sr, Value: owned}
		}
	}
	fresh.SourceRetirement = &iosPacketSourceRetirement{RequestID: store.ID("ios_source_retire"), CloseRequestID: requestID, FenceRequestID: store.ID("ios_source_fence"), Input: input, Hold: hold, FenceController: current, FenceControllerPreparationID: nativeController, OriginalControlState: state, ControlProofRefs: proofs, EventAfter: fresh.EventAfter}
	fresh.Closing = true
	docs = append(docs, guards...)
	docs = append(docs, store.DeviceBindingGuard(current), store.Doc{Kind: "ios_packet_capture", ID: fresh.Plan.Owner.CaptureID, Workspace: fresh.WorkspaceID, Expected: &revision, Value: fresh})
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	err = s.n.DB.Batch(persist, docs, "network.ios_packet_source_retirement_intent", fresh.BindingID, iosPacketCaptureEvent(fresh))
	if err == nil {
		s.n.mu.Lock()
		if listener := s.n.listeners[owned.SessionID]; listener != nil {
			listener.session = owned
		}
		s.n.mu.Unlock()
	}
	return fresh, err
}

func (s *IOSPacketCaptureService) sourceQuery(r iosPacketCaptureRecord, nativeController, request string) contracts.NativeIOSPacketSourceObserveRequest {
	return contracts.NativeIOSPacketSourceObserveRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, ControllerPreparationID: nativeController, SourceIdentity: r.Plan.IOSPacketTunnelPlan.SourceIdentity, RequestID: request}
}

func (s *IOSPacketCaptureService) retireSource(ctx context.Context, session Session, r iosPacketCaptureRecord, requestID string, input contracts.NetworkCaptureSourceTerminationRequest, hold contracts.Hold) error {
	adapter, ok := s.config.Adapter.(providers.IOSPacketSourceAdapter)
	if !ok {
		return errors.New("IOS_PACKET_SOURCE_RETIREMENT_UNAVAILABLE")
	}
	var err error
	if r.SourceRetirement == nil {
		r, err = s.admitSourceRetirement(ctx, session, r, requestID, input, hold)
		if err != nil {
			return err
		}
	}
	q := r.SourceRetirement
	if q.Input != input || !sameAndroidSourceHold(q.Hold, hold) {
		return errors.New("IOS_PACKET_SOURCE_INTENT_CHANGED")
	}
	if r.Closed {
		if !iosPacketSourceRetirementComplete(r) {
			return errors.New("IOS_PACKET_SOURCE_RETIREMENT_UNCONFIRMED")
		}
		return s.Close(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
	}
	r, err = s.finishSourceRetirement(ctx, r, adapter, false)
	if err != nil {
		return err
	}
	return s.Close(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
}

// finishSourceRetirement advances the exact SourceRetirement already persisted
// on this capture. FenceDispatched is the durable effect boundary: a completed
// fence is observed by RequestID, never sent again. RetirementDispatched is the
// equivalent boundary for the source-retirement effect.
func (s *IOSPacketCaptureService) finishSourceRetirement(ctx context.Context, r iosPacketCaptureRecord, adapter providers.IOSPacketSourceAdapter, releasedHold bool) (iosPacketCaptureRecord, error) {
	q := r.SourceRetirement
	if q == nil {
		return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_OWNER_CHANGED")
	}
	if !q.FenceDispatched && releasedHold {
		return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_FENCE_NOT_DISPATCHED")
	}
	if !q.FenceDispatched && (q.Fence != nil || q.FenceProofRef != "" || q.RetirementDispatched || q.Proof != nil || q.Result != nil) {
		return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_OWNER_CHANGED")
	}
	if q.RetirementDispatched && (q.Fence == nil || q.FenceProofRef == "" || q.Proof == nil) {
		return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_OWNER_CHANGED")
	}
	if !q.RetirementDispatched && (q.Fence != nil || q.FenceProofRef != "" || q.Proof != nil || q.Result != nil) {
		return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_OWNER_CHANGED")
	}
	current, nativeController, guards, err := s.sourceController(ctx, r)
	if err != nil {
		return r, err
	}
	if current.ActiveInputID != "" {
		return r, errors.New("DEVICE_BUSY")
	}
	if releasedHold {
		if current.HoldID != "" {
			return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_DEVICE_REOWNED")
		}
	} else if current.HoldID != q.Hold.HoldID {
		return r, errors.New("DEVICE_BUSY")
	}
	if !q.FenceDispatched {
		bootstrap := q.FenceController.IosAgentControl.BootstrapSHA256
		if nativeController != q.FenceControllerPreparationID || current.IosAgentControl.BootstrapSHA256 != bootstrap {
			return r, errors.New("IOS_PACKET_SOURCE_CONTROLLER_MISMATCH")
		}
		current, err = s.n.FenceCaptureSource(ctx, r.WorkspaceID, current.DeviceID, nativeController, bootstrap, q.Hold)
		if err != nil {
			return r, err
		}
		request := contracts.NativeIOSPacketSourceFenceRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, ControllerPreparationID: nativeController, SourceIdentity: r.Plan.IOSPacketTunnelPlan.SourceIdentity, RequestID: q.FenceRequestID, HostStopRequestID: r.StopRequestID}
		_, err = adapter.IOSPacketSourceFence(ctx, current, r.Plan, request, func() error {
			var admissionErr error
			r, admissionErr = s.updateSourceRetirement(ctx, r, append(guards, store.DeviceBindingGuard(current)), func(row *iosPacketCaptureRecord) error {
				if row.SourceRetirement.FenceDispatched {
					return errSourceAlreadyAdmitted
				}
				row.SourceRetirement.FenceDispatched = true
				return nil
			})
			return admissionErr
		})
		if err != nil {
			return r, err
		}
	}
	q = r.SourceRetirement
	if !q.RetirementDispatched {
		observation, readErr := adapter.IOSPacketSourceObserve(ctx, current, r.Plan, s.sourceQuery(r, nativeController, q.FenceRequestID))
		if readErr != nil {
			return r, readErr
		}
		fence := observation.Fence
		var frontier contracts.IOSPacketSourceFrontierInventory
		if fence.Operation.RequestID != q.FenceRequestID || fence.ControllerPreparationID != q.FenceControllerPreparationID || fence.Operation.State != "completed" ||
			contracts.DecodeJSON([]byte(fence.FrontierJson), &frontier) != nil || frontier.HostStopRequestID != r.StopRequestID || observation.Capture.EventHighWatermark != fence.EventHighWatermark {
			return r, errors.New("IOS_PACKET_SOURCE_FENCE_UNCONFIRMED")
		}
		if err = iosPacketCutFacts(r, observation.Capture); err != nil {
			return r, err
		}
		if fence.IosForegroundHandoff == nil && observation.Capture.State != "closed" {
			return r, errors.New("IOS_PACKET_SOURCE_CONTROL_UNCONFIRMED")
		}
		if facts := fence.IosForegroundHandoff; facts != nil && (facts.RequestID != q.FenceRequestID || facts.ControlQuiescent == nil || !*facts.ControlQuiescent) {
			return r, errors.New("IOS_PACKET_SOURCE_CONTROL_UNCONFIRMED")
		}
		fenceRef, releaseFence, putErr := s.sourceEvidence(ctx, r, "ios-packet-source-fence", fence)
		if putErr != nil {
			return r, putErr
		}
		defer releaseFence()
		packetRef, releasePacket, putErr := s.sourceEvidence(ctx, r, "ios-packet-source-platform", observation)
		if putErr != nil {
			return r, putErr
		}
		defer releasePacket()
		hostRef, hostErr := s.retiredSourceHost(ctx, r)
		if hostErr != nil {
			return r, hostErr
		}
		proofs := slices.Clone(q.ControlProofRefs)
		if q.OriginalControlState == "current_quiescent" {
			if nativeController != r.Plan.Owner.PreparationID && (fence.IosForegroundHandoff == nil || fence.IosForegroundHandoff.ControlQuiescent == nil || !*fence.IosForegroundHandoff.ControlQuiescent) {
				return r, errors.New("IOS_PACKET_SOURCE_CONTROL_UNCONFIRMED")
			}
			controlRef, releaseControl, controlErr := s.sourceEvidence(ctx, r, "ios-packet-source-control", map[string]any{"controller": q.FenceController, "configurationPreparationId": q.FenceControllerPreparationID, "fence": fence, "originalCaptureAlreadyClosed": observation.Capture.State == "closed"})
			if controlErr != nil {
				return r, controlErr
			}
			defer releaseControl()
			proofs = []string{controlRef}
		}
		proof := contracts.IOSPacketSourceRetirementProof{RequestID: q.RequestID, SourceResourceID: iosPacketCaptureResource(r).ResourceID, OriginalPreparationID: q.Input.PreparationID, OriginalControlBootstrapSHA256: q.Input.IosAgentControlBootstrapSHA256, ControllerPreparationID: nativeController, ControllerControlBootstrapSHA256: current.IosAgentControl.BootstrapSHA256, ControlKind: "ios_agent_control", FenceRequestID: q.FenceRequestID, FenceProofRef: fenceRef, PacketSourceProofRef: packetRef, FrontierSHA256: fence.FrontierSHA256, OriginalControlState: q.OriginalControlState, ControlProofRefs: proofs, HostCarrierProofRef: hostRef, ProviderRunID: observation.Capture.IosPacketTunnel.ProviderRunID}
		request := contracts.NativeIOSPacketSourceRetirementRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, ControllerPreparationID: nativeController, SourceIdentity: r.Plan.IOSPacketTunnelPlan.SourceIdentity, RequestID: q.RequestID, Proof: proof}
		result, retireErr := adapter.IOSPacketSourceRetirement(ctx, current, r.Plan, request, func() error {
			var admissionErr error
			r, admissionErr = s.updateSourceRetirement(ctx, r, append(guards, store.DeviceBindingGuard(current)), func(row *iosPacketCaptureRecord) error {
				item := row.SourceRetirement
				if item.RetirementDispatched {
					return errSourceAlreadyAdmitted
				}
				item.Fence, item.FenceProofRef, item.Proof, item.RetirementController = &fence, fenceRef, &proof, &current
				item.RetirementDispatched = true
				return nil
			})
			return admissionErr
		})
		if retireErr != nil {
			return r, retireErr
		}
		r, err = s.saveSourceResult(ctx, r, result)
		if err != nil {
			return r, err
		}
	} else if q.Result == nil {
		observation, readErr := adapter.IOSPacketSourceObserve(ctx, current, r.Plan, s.sourceQuery(r, nativeController, q.RequestID))
		if readErr != nil {
			return r, readErr
		}
		r, err = s.saveSourceResult(ctx, r, observation.Capture)
		if err != nil {
			return r, err
		}
	}
	drained, drainErr := s.drainSourceRetirement(ctx, r, current, nativeController, adapter)
	if drainErr != nil || drained.SourceRetirement.EventAfter != drained.SourceRetirement.EventHigh {
		// Event import is historical evidence. The exact platform cut in
		// saveSourceResult already made the device reusable, so a journal page
		// failure must not re-open the source or keep the device fenced.
		gapErr := errors.Join(errors.New("IOS_PACKET_SOURCE_JOURNAL_GAP"), drainErr)
		persist, cancel := capturePersistence(context.WithoutCancel(ctx))
		defer cancel()
		drained, _ = s.updateSourceRetirement(persist, drained, nil, func(row *iosPacketCaptureRecord) error {
			row.SourceRetirement.EvidenceGap = gapErr.Error()
			return nil
		}, iosPacketCaptureEvent(drained))
	}
	return drained, nil
}

// resumeReleasedSourceRetirement is the only path allowed to continue an iOS
// source retirement after its immutable Run hold has been released. It resumes
// an already-fenced effect; it never acquires or manufactures device ownership.
func (s *IOSPacketCaptureService) resumeReleasedSourceRetirement(ctx context.Context, r iosPacketCaptureRecord) (iosPacketCaptureRecord, bool, error) {
	q := r.SourceRetirement
	if q == nil || iosPacketSourceRetirementComplete(r) {
		return r, false, nil
	}
	if q.RequestID == "" || q.CloseRequestID == "" || q.FenceRequestID == "" || r.Plan.PlanHash == "" || r.Plan.IOSPacketTunnelPlan == nil {
		return r, true, errors.New("IOS_PACKET_SOURCE_RETIREMENT_OWNER_CHANGED")
	}
	if q.Hold.HoldID == "" {
		return r, false, nil
	}
	if q.Input.PreparationID != r.Plan.Owner.PreparationID || q.Input.ControllerArtifact != "" || q.Input.ControllerTestArtifact != "" ||
		q.Input.IosAgentControlBootstrapSHA256 != r.Device.IosAgentControl.BootstrapSHA256 ||
		q.FenceControllerPreparationID != q.FenceController.IosAgentControl.ControlPreparationID ||
		q.FenceController.DeviceID != r.Device.DeviceID || q.FenceController.PlatformIdentityRef != r.Device.PlatformIdentityRef {
		return r, true, errors.New("IOS_PACKET_SOURCE_RETIREMENT_INTENT_CHANGED")
	}
	var storedHold contracts.Hold
	if _, err := s.n.DB.GetInWorkspace(ctx, "hold", q.Hold.HoldID, r.WorkspaceID, &storedHold); err != nil {
		return r, true, err
	}
	if storedHold.State != "released" {
		return r, false, nil
	}
	if !sameReleasedIOSSourceHold(q.Hold, storedHold) {
		return r, true, errors.New("IOS_PACKET_SOURCE_RETIREMENT_HOLD_CHANGED")
	}
	var session Session
	if _, err := s.n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Owner.NetworkSessionID, r.WorkspaceID, &session); err != nil {
		return r, true, err
	}
	if session.SessionID != r.Plan.Owner.NetworkSessionID || session.WorkspaceID != r.WorkspaceID || session.DeviceID != r.Plan.Owner.DeviceID ||
		session.Owner.Kind != "run" || session.Owner.RunID != storedHold.OwnerID || session.Capture.Facts.NativeCaptureID != r.Plan.Owner.CaptureID ||
		session.Capture.Scope.Authority.DefinitionHash == "" || session.Capture.Scope.Authority.DefinitionHash != session.Owner.DefinitionHash {
		return r, true, errors.New("IOS_PACKET_SOURCE_RETIREMENT_SESSION_CHANGED")
	}
	var run contracts.Run
	if _, err := s.n.DB.GetInWorkspace(ctx, "run", storedHold.OwnerID, r.WorkspaceID, &run); err != nil {
		return r, true, err
	}
	if run.RunID != storedHold.OwnerID || run.WorkspaceID != r.WorkspaceID || run.SealedAt == "" || run.DefinitionHash == "" ||
		run.DefinitionHash != session.Owner.DefinitionHash || run.NetworkSessions[session.DeviceID] != session.SessionID ||
		!slices.Contains(run.DeviceIDs, session.DeviceID) || !slices.Contains(run.AttemptIDs, r.AttemptID) {
		return r, true, errors.New("IOS_PACKET_SOURCE_RETIREMENT_RUN_NOT_CLOSED")
	}
	var selected contracts.Attempt
	if _, err := s.n.DB.GetInWorkspace(ctx, "attempt", r.AttemptID, r.WorkspaceID, &selected); err != nil {
		return r, true, err
	}
	if selected.AttemptID != r.AttemptID || selected.RunID != run.RunID || selected.DeviceID != session.DeviceID ||
		selected.BindingID != r.BindingID || selected.DefinitionHash != run.DefinitionHash || selected.HoldID != storedHold.HoldID ||
		selected.EpochAtStart != storedHold.Epoch || selected.SealedAt == "" {
		return r, true, errors.New("IOS_PACKET_SOURCE_RETIREMENT_ATTEMPT_NOT_CLOSED")
	}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := s.n.DB.GetInWorkspace(ctx, "attempt", id, r.WorkspaceID, &attempt); err != nil {
			return r, true, err
		}
		if attempt.AttemptID != id || attempt.RunID != run.RunID || attempt.SealedAt == "" {
			return r, true, errors.New("IOS_PACKET_SOURCE_RETIREMENT_ATTEMPT_NOT_CLOSED")
		}
	}
	current, err := s.n.captureRetirementDevice(ctx, r.Device)
	if err != nil {
		return r, true, err
	}
	// Runner sessions and boots are replaceable while the already-fenced source
	// is retired. Device identity and the Agent App Group remain fixed;
	// sourceController verifies the replacement delivery before native I/O.
	if current.DeviceID != r.Device.DeviceID || current.Platform != "ios" || current.Kind != "physical" ||
		current.PlatformIdentityRef != r.Device.PlatformIdentityRef ||
		current.HoldID != "" || current.ActiveInputID != "" {
		return r, true, errors.New("IOS_PACKET_SOURCE_RETIREMENT_DEVICE_CHANGED")
	}
	adapter, ok := s.config.Adapter.(providers.IOSPacketSourceAdapter)
	if !ok {
		return r, true, errors.New("IOS_PACKET_SOURCE_RETIREMENT_UNAVAILABLE")
	}
	continued, err := s.finishSourceRetirement(ctx, r, adapter, true)
	return continued, true, err
}

func sameReleasedIOSSourceHold(expected, actual contracts.Hold) bool {
	return expected.HoldID != "" && expected.HoldID == actual.HoldID &&
		expected.DeviceID == actual.DeviceID && expected.WorkspaceID == actual.WorkspaceID &&
		expected.OwnerKind == "run" && expected.OwnerKind == actual.OwnerKind &&
		expected.OwnerID == actual.OwnerID && expected.Epoch == actual.Epoch &&
		expected.SessionID == actual.SessionID && expected.PrincipalID == actual.PrincipalID &&
		actual.State == "released" && actual.ReleaseProof != ""
}

// iosPacketCutFacts proves the reusable-device boundary. A disconnected or
// invalid system VPN is the current-platform effect cut; producer and journal
// receipts are retained separately as historical evidence.
func iosPacketCutFacts(r iosPacketCaptureRecord, result contracts.NativeNetworkCaptureResult) error {
	facts := result.IosPacketTunnel
	if facts == nil || r.Plan.IOSPacketTunnelPlan == nil ||
		facts.OSStatusObservedAt == "" || facts.ConfigurationObservedAt == "" ||
		!((facts.SystemVPNStatus == "disconnected" && facts.ConfigurationPresence == "present") || (facts.SystemVPNStatus == "invalid" && facts.ConfigurationPresence == "absent")) {
		return errors.New("IOS_PACKET_SOURCE_PLATFORM_RETIREMENT_UNCONFIRMED")
	}
	lease := facts.ConfigurationLease
	if lease.LeaseID != r.Plan.Owner.NetworkSessionID || lease.NetworkSessionID != lease.LeaseID ||
		lease.ConfigurationID != r.Plan.IOSPacketTunnelPlan.SourceIdentity.ConfigurationID ||
		lease.BaselineHash != r.Plan.IOSPacketTunnelPlan.ConfigurationBaselineHash ||
		lease.ConfigurationHash == "" || lease.ObservedAt == "" ||
		lease.State != "retained-inactive" && lease.State != "not-acquired" ||
		lease.State == "not-acquired" && lease.ConfigurationHash != lease.BaselineHash ||
		lease.State == "retained-inactive" && (facts.SystemVPNStatus != "disconnected" ||
			facts.ConfigurationPresence != "present" || !iosPacketRetainedHashRecorded(r, lease)) {
		// retained-inactive is the native proof that the retained configuration
		// is disconnected and has no on-demand rule capable of restarting the
		// retired carrier. not-acquired has no profile or tunnel to reactivate.
		return errors.New("IOS_PACKET_SOURCE_CONFIGURATION_CUT_UNCONFIRMED")
	}
	return nil
}

// The retained configuration is the session-applied profile (plan settings,
// on-demand disabled), not necessarily the ownerless persistent profile. Its
// actual readback must match a hash the Engine already accepted for this exact
// lease: the last validated native receipt of this capture, or the ownerless
// persistent profile. An unrecorded hash is a cut failure, never an evidence gap.
func iosPacketRetainedHashRecorded(r iosPacketCaptureRecord, lease contracts.IOSPacketTunnelConfigurationLeaseFacts) bool {
	plan := r.Plan.IOSPacketTunnelPlan
	if lease.ConfigurationHash == "" {
		return false
	}
	if lease.ConfigurationHash == plan.PersistentConfigurationHash {
		return true
	}
	prior := r.Result.IosPacketTunnel
	if prior == nil {
		return false
	}
	recorded := prior.ConfigurationLease
	// Before taking a held lease, TunnelController reads back the same applied
	// hash. A provider exit can leave held as our last confirmed receipt. The
	// current fence must still observe this exact configuration as inactive.
	return (recorded.State == "retained-inactive" || recorded.State == "held") && recorded.LeaseID == lease.LeaseID &&
		recorded.NetworkSessionID == lease.NetworkSessionID && recorded.ConfigurationID == lease.ConfigurationID &&
		recorded.BaselineHash == lease.BaselineHash && recorded.ConfigurationHash == lease.ConfigurationHash
}

// iosPacketEvidenceFacts is persisted as a report gap after the device cut has
// succeeded. It never holds the device lane.
func iosPacketEvidenceFacts(r iosPacketCaptureRecord, result contracts.NativeNetworkCaptureResult) error {
	facts := result.IosPacketTunnel
	if facts == nil || !result.TunClosed || !result.ProducersRetired ||
		facts.PacketPumpState != "retired" || facts.CarrierState != "closed" ||
		facts.ConfigurationRestored || facts.ConfigurationRestoredHash != "" {
		return errors.New("IOS_PACKET_SOURCE_EVIDENCE_INCOMPLETE")
	}
	return nil
}

func (s *IOSPacketCaptureService) sourceEvidence(ctx context.Context, r iosPacketCaptureRecord, kind string, value any) (string, func(), error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", nil, err
	}
	item, release, err := s.n.Evidence.PutPinned(ctx, r.WorkspaceID, kind, body)
	if err != nil {
		return "", nil, err
	}
	return item.EvidenceID, release, nil
}

func (s *IOSPacketCaptureService) retiredSourceHost(ctx context.Context, r iosPacketCaptureRecord) (string, error) {
	if r.CarrierID == "" {
		return "", nil
	}
	if _, err := s.n.retireCaptureCarrier(ctx, r.WorkspaceID, r.CarrierID, r.EngineInstance != s.config.EngineInstance); err != nil {
		return "", err
	}
	var carrier contracts.NetworkCaptureCarrier
	if _, err := s.n.DB.GetInWorkspace(ctx, "network_capture_carrier", r.CarrierID, r.WorkspaceID, &carrier); err != nil {
		return "", err
	}
	var closure contracts.ResourceClosure
	if _, err := s.n.DB.GetInWorkspace(ctx, "closure", carrier.ResourceID, r.WorkspaceID, &closure); err != nil {
		return "", err
	}
	want := carrierResource(carrier)
	if carrier.Owner != r.Plan.Owner || carrier.State != "closed" || closure.ResourceID != want.ResourceID || closure.Kind != want.Kind ||
		closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID ||
		captureHash(closure.Metadata) != captureHash(want.Metadata) || closure.Status != "closed" || closure.ProofRef == "" {
		return "", errors.New("NETWORK_CAPTURE_CARRIER_RETIRE_UNCONFIRMED")
	}
	return closure.ProofRef, nil
}

func (s *IOSPacketCaptureService) saveSourceResult(ctx context.Context, r iosPacketCaptureRecord, result contracts.NativeNetworkCaptureResult) (iosPacketCaptureRecord, error) {
	q := r.SourceRetirement
	if q == nil || !q.RetirementDispatched || q.Proof == nil || result.Operation.RequestID != q.RequestID || result.Operation.Kind != "source_retirement" ||
		result.Operation.State != "completed" {
		return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_UNCONFIRMED")
	}
	if err := iosPacketCutFacts(r, result); err != nil {
		return r, err
	}
	evidenceGap := iosPacketEvidenceFacts(r, result)
	if result.AdmissionProof == nil || result.AdmissionProof.Basis != "ios_packet_source_retired_and_generation_fenced" ||
		result.AdmissionProof.IosSourceRetirement == nil || captureHash(*result.AdmissionProof.IosSourceRetirement) != captureHash(*q.Proof) {
		evidenceGap = errors.Join(evidenceGap, errors.New("IOS_PACKET_SOURCE_ADMISSION_EVIDENCE_INCOMPLETE"))
	}
	var gap map[string]any
	if evidenceGap != nil {
		gap = iosPacketCaptureEvent(r)
		gap["reason"] = "ios_packet_source_evidence_incomplete"
		gap["errorCode"] = evidenceGap.Error()
	}
	return s.updateSourceRetirement(ctx, r, nil, func(row *iosPacketCaptureRecord) error {
		if row.SourceRetirement.Result != nil && captureHash(*row.SourceRetirement.Result) != captureHash(result) {
			return errors.New("IOS_PACKET_SOURCE_FINAL_RESULT_CHANGED")
		}
		row.SourceRetirement.Result, row.SourceRetirement.EventHigh = &result, result.EventHighWatermark
		if evidenceGap != nil {
			row.SourceRetirement.EvidenceGap = evidenceGap.Error()
		} else {
			row.SourceRetirement.EvidenceGap = ""
		}
		return nil
	}, gap)
}

func (s *IOSPacketCaptureService) drainSourceRetirement(ctx context.Context, r iosPacketCaptureRecord, current contracts.Device, nativeController string, adapter providers.IOSPacketSourceAdapter) (iosPacketCaptureRecord, error) {
	q := r.SourceRetirement
	if q == nil || q.Result == nil {
		return r, errors.New("IOS_PACKET_SOURCE_RETIREMENT_UNCONFIRMED")
	}
	for q.EventAfter != q.EventHigh {
		request := contracts.NativeIOSPacketSourceEventsRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, ControllerPreparationID: nativeController, SourceIdentity: r.Plan.IOSPacketTunnelPlan.SourceIdentity, After: q.EventAfter, Limit: 100}
		page, err := adapter.IOSPacketSourceEvents(ctx, current, request)
		if err != nil {
			return r, err
		}
		if page.EventHighWatermark != q.EventHigh {
			return r, errors.New("IOS_PACKET_CAPTURE_FINAL_EVENT_HIGH_CHANGED")
		}
		originalAfter := q.EventAfter
		var docs []store.Doc
		var gap map[string]any
		for _, event := range page.Events {
			if gap == nil && iosPacketNativeGap(event.EventJson) {
				gap = iosPacketCaptureEvent(r)
				gap["reason"], gap["nativeEventSequence"], gap["sha256"] = "ios_packet_native_capture_unconfirmed", event.Sequence, event.Sha256
			}
			docs = append(docs, store.Doc{Kind: "ios_packet_capture_event", ID: r.Plan.Owner.CaptureID + ":" + event.Sequence, Workspace: r.WorkspaceID, CreateOnly: true, Value: event})
		}
		r, err = s.updateSourceRetirement(ctx, r, docs, func(row *iosPacketCaptureRecord) error {
			if row.SourceRetirement.EventAfter != originalAfter || row.SourceRetirement.EventHigh != page.EventHighWatermark {
				return store.ErrConflict
			}
			row.SourceRetirement.EventAfter = page.NextAfter
			return nil
		}, gap)
		if err != nil {
			return r, err
		}
		q = r.SourceRetirement
	}
	return r, nil
}

func iosPacketSourceRetirementComplete(r iosPacketCaptureRecord) bool {
	q := r.SourceRetirement
	return q != nil && q.Fence != nil && q.FenceProofRef != "" && q.Fence.Operation.RequestID == q.FenceRequestID && q.Fence.Operation.State == "completed" &&
		q.Proof != nil && contracts.Validate("IOSPacketSourceRetirementProof", q.Proof) == nil && q.RetirementDispatched && q.Result != nil &&
		q.Result.Operation.RequestID == q.RequestID && q.Result.Operation.Kind == "source_retirement" && q.Result.Operation.State == "completed" &&
		iosPacketCutFacts(r, *q.Result) == nil
}
