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

type harmonySourceRetirement struct {
	RequestID             string                                           `json:"requestId"`
	CloseRequestID        string                                           `json:"closeRequestId"`
	FenceRequestID        string                                           `json:"fenceRequestId"`
	Input                 contracts.NetworkCaptureSourceTerminationRequest `json:"input"`
	Controller            contracts.Device                                 `json:"controller"`
	SourceResourceID      string                                           `json:"sourceResourceId"`
	FenceDispatched       bool                                             `json:"fenceDispatched"`
	Fence                 *contracts.NativeNetworkCaptureSourceFenceResult `json:"fence,omitempty"`
	FenceProofRef         string                                           `json:"fenceProofRef,omitempty"`
	TerminationDispatched bool                                             `json:"terminationDispatched"`
	Proof                 *contracts.CaptureSourceTerminationProof         `json:"proof,omitempty"`
	RetirementDispatched  bool                                             `json:"retirementDispatched"`
	RetirementController  *contracts.Device                                `json:"retirementController,omitempty"`
	OriginalResult        contracts.NativeNetworkCaptureResult             `json:"originalResult"`
}

type preparationCaptureObservation struct {
	Record contracts.PreparationRecord
	Device contracts.Device
}
type preparationCaptureObservationKey struct{}
type sourceCaptureObservationKey struct{}

var errSourceAlreadyAdmitted = errors.New("NETWORK_CAPTURE_SOURCE_ALREADY_ADMITTED")

// Package retirement is a separate resource fact, never a native Stop receipt.
type executorCaptureRetirement struct {
	Scope         providers.ExecutorReplacementScope `json:"scope"`
	CaptureID     string                             `json:"captureId"`
	GracefulError string                             `json:"gracefulError,omitempty"`
	ProofRef      string                             `json:"proofRef,omitempty"`
}

type captureExecutorReplacement struct {
	Public contracts.ExecutorReplacement      `json:"public"`
	Scope  providers.ExecutorReplacementScope `json:"scope"`
}

func validateExecutorCapture(r androidCaptureRecord, prep contracts.PreparationRecord, device contracts.Device, scope providers.ExecutorReplacementScope) error {
	if scope.Device.DeviceID != device.DeviceID || scope.PreparationID != prep.PreparationID || scope.PackageID != "dev.vilox.mobile" || scope.Hardware != device.PlatformIdentityRef || scope.ReplacementID == "" ||
		device.Platform != "android" || !device.Fenced || device.HoldID != "" || device.ActiveInputID != "" ||
		prep.PreparationID != r.Capture.Owner.PreparationID || prep.WorkspaceID != r.Capture.WorkspaceID || prep.DeviceID != device.DeviceID || device.PreparationID != prep.PreparationID ||
		device.DeviceID != r.Device.DeviceID || device.PlatformIdentityRef != r.Device.PlatformIdentityRef || device.Kind != r.Device.Kind || device.SessionID == "" || device.SessionID != r.Device.SessionID || device.BootIdentity == "" || device.BootIdentity != r.Device.BootIdentity ||
		r.Ownership.Kind != "manual" {
		return errors.New("ANDROID_CAPTURE_EXECUTOR_OWNER_CHANGED")
	}
	return nil
}

// Explicit replacement fences the original manual session before trying its
// ordinary Stop. A native failure remains recorded, but cannot veto retirement
// of the precisely owned executor; ownership/storage failures still veto it.
func (n *Netplane) BeforeExecutorRetirement(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device, scope providers.ExecutorReplacementScope) error {
	if n.AndroidCapture == nil {
		return nil
	}
	n.mu.Lock()
	var owner androidCaptureOwner
	_, err := n.DB.Get(ctx, "android_capture_owner", device.DeviceID, &owner)
	if errors.Is(err, store.ErrNotFound) || err == nil && owner.CaptureID == "" {
		n.mu.Unlock()
		return nil
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	r, _, err := n.AndroidCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
	if err == nil {
		err = validateExecutorCapture(r, prep, device, scope)
	}
	var replacement captureExecutorReplacement
	var rr int64
	if err == nil {
		rr, err = n.DB.GetInWorkspace(ctx, "executor_replacement", scope.ReplacementID, prep.WorkspaceID, &replacement)
		if err == nil && (replacement.Public.State != "closing" || replacement.Public.Stage != "host" || replacement.Public.PrincipalID != r.Capture.PrincipalID || captureHash(replacement.Scope) != captureHash(scope)) {
			err = errors.New("ANDROID_CAPTURE_EXECUTOR_OWNER_CHANGED")
		}
	}
	var guards []store.Doc
	if err == nil {
		guards, err = n.AndroidCapture.operationGuardsLocked(ctx, r, true)
	}
	var session Session
	var sr int64
	if err == nil {
		sr, err = n.DB.GetInWorkspace(ctx, "network_session", r.Capture.SessionID, prep.WorkspaceID, &session)
	}
	var fact executorCaptureRetirement
	var fr int64
	create := false
	if err == nil {
		fr, err = n.DB.GetInWorkspace(ctx, "capture_executor_retirement", scope.ReplacementID, prep.WorkspaceID, &fact)
		if errors.Is(err, store.ErrNotFound) {
			fact = executorCaptureRetirement{Scope: scope, CaptureID: r.Capture.CaptureID}
			create = true
			err = nil
		} else if err == nil && (captureHash(fact.Scope) != captureHash(scope) || fact.CaptureID != r.Capture.CaptureID) {
			err = errors.New("ANDROID_CAPTURE_EXECUTOR_OWNER_CHANGED")
		}
	}
	if err == nil {
		session.State = "unresolved"
		// operationGuardsLocked includes a read-only session guard; use the
		// same revision for the no-borrow fence rather than writing it twice.
		for i := range guards {
			if guards[i].Kind == "network_session" && guards[i].ID == session.SessionID {
				guards[i] = store.Doc{Kind: "network_session", ID: session.SessionID, Workspace: prep.WorkspaceID, Value: session, Expected: &sr}
			}
		}
		factDoc := store.Doc{Kind: "capture_executor_retirement", ID: scope.ReplacementID, Workspace: prep.WorkspaceID, Value: fact, Expected: &fr}
		if create {
			factDoc.Expected, factDoc.CreateOnly = nil, true
		}
		guards = append(guards, factDoc, store.Doc{Kind: "executor_replacement", ID: scope.ReplacementID, Workspace: prep.WorkspaceID, Expected: &rr, ReadOnly: true})
		err = n.DB.Batch(ctx, guards, "network.capture_executor_retirement_admitted", r.Capture.BindingID, map[string]any{"replacementId": scope.ReplacementID, "captureId": r.Capture.CaptureID})
		if err == nil && n.listeners[session.SessionID] != nil {
			n.listeners[session.SessionID].session = session
		}
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	gracefulErr := n.BeforePreparationClose(ctx, prep, device, nil)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Only the capture owner's explicit unsettled-Stop result permits package
	// retirement to replace graceful closure. Carrier, ownership, journal and
	// durability failures are not evidence of that condition.
	if gracefulErr != nil && gracefulErr.Error() != "ANDROID_CAPTURE_STOP_UNCONFIRMED" {
		return gracefulErr
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	r, _, err = n.AndroidCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
	if err == nil {
		err = validateExecutorCapture(r, prep, device, scope)
	}
	if err == nil && r.Capture.State == "closed" {
		guards, err = n.androidCaptureProofLocked(ctx, session)
	} else if err == nil {
		guards, err = n.AndroidCapture.operationGuardsLocked(ctx, r, true)
	}
	if err != nil {
		return err
	}
	fr, err = n.DB.GetInWorkspace(ctx, "capture_executor_retirement", scope.ReplacementID, prep.WorkspaceID, &fact)
	if err != nil {
		return err
	}
	if gracefulErr != nil {
		fact.GracefulError = gracefulErr.Error()
	}
	guards = append(guards, store.Doc{Kind: "capture_executor_retirement", ID: scope.ReplacementID, Workspace: prep.WorkspaceID, Value: fact, Expected: &fr})
	return n.DB.Batch(ctx, guards, "network.capture_executor_graceful_observed", r.Capture.BindingID, map[string]any{"replacementId": scope.ReplacementID, "gracefulClosed": gracefulErr == nil})
}

func (n *Netplane) AfterExecutorRetirement(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device, scope providers.ExecutorReplacementScope, proof string) error {
	if n.AndroidCapture == nil {
		return nil
	}
	n.mu.Lock()
	// This is the Authority's already accepted platform transaction, not a
	// caller-supplied assertion or a replacement native protocol response.
	var replacement captureExecutorReplacement
	rr, err := n.DB.GetInWorkspace(ctx, "executor_replacement", scope.ReplacementID, prep.WorkspaceID, &replacement)
	if err == nil && (replacement.Public.State != "retired" || replacement.Public.Stage != "resources" || replacement.Public.ProofRef != proof || proof == "" || captureHash(replacement.Scope) != captureHash(scope)) {
		err = errors.New("EXECUTOR_RETIREMENT_UNCONFIRMED")
	}
	var fact executorCaptureRetirement
	var fr int64
	if err == nil {
		fr, err = n.DB.GetInWorkspace(ctx, "capture_executor_retirement", scope.ReplacementID, prep.WorkspaceID, &fact)
	}
	if errors.Is(err, store.ErrNotFound) && rr != 0 {
		var owner androidCaptureOwner
		_, err = n.DB.Get(ctx, "android_capture_owner", device.DeviceID, &owner)
		if errors.Is(err, store.ErrNotFound) || err == nil && owner.CaptureID == "" {
			n.mu.Unlock()
			return nil
		}
		if err == nil {
			err = errors.New("ANDROID_CAPTURE_EXECUTOR_OWNER_CHANGED")
		}
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	r, cr, err := n.AndroidCapture.record(ctx, prep.WorkspaceID, fact.CaptureID)
	if err == nil {
		err = validateExecutorCapture(r, prep, device, scope)
	}
	if err == nil && (captureHash(fact.Scope) != captureHash(scope) || fact.ProofRef != "" && fact.ProofRef != proof) {
		err = errors.New("ANDROID_CAPTURE_EXECUTOR_OWNER_CHANGED")
	}
	if err == nil && fact.ProofRef == "" {
		var session Session
		var sr int64
		sr, err = n.DB.GetInWorkspace(ctx, "network_session", r.Capture.SessionID, prep.WorkspaceID, &session)
		if err == nil && (session.Owner.Kind != "manual" || session.Owner.RunID != "" || sessionPrincipal(session) != r.Capture.PrincipalID || session.Capture.Facts.NativeCaptureID != fact.CaptureID || session.DeviceID != device.DeviceID) {
			err = errors.New("ANDROID_CAPTURE_SESSION_OWNER_CHANGED")
		}
		docs := []store.Doc{{Kind: "executor_replacement", ID: scope.ReplacementID, Workspace: prep.WorkspaceID, Expected: &rr, ReadOnly: true}, {Kind: "network_session", ID: session.SessionID, Workspace: prep.WorkspaceID, Expected: &sr, ReadOnly: true}}
		data := captureEvent(r)
		if err == nil && r.Capture.State != "closed" {
			var guards []store.Doc
			guards, err = n.AndroidCapture.operationGuardsLocked(ctx, r, true)
			if err == nil {
				for _, g := range guards {
					if g.Kind != "android_capture_owner" && g.Kind != "closure" && g.Kind != "network_session" {
						docs = append(docs, g)
					}
				}
				var resource contracts.ResourceClosure
				var revision int64
				revision, err = n.DB.GetInWorkspace(ctx, "closure", r.Capture.ResourceID, prep.WorkspaceID, &resource)
				if err == nil {
					resource.Status, resource.ProofRef, resource.Reason = "closed", proof, "executor package retired; native Stop and incomplete traffic remain unchanged"
					docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: prep.WorkspaceID, Expected: &revision, Value: resource})
				}
				for _, g := range guards {
					if g.Kind == "android_capture_owner" {
						g.ReadOnly, g.Value = false, androidCaptureOwner{DeviceID: device.DeviceID}
						docs = append(docs, g)
					}
				}
				// Resource closure does not manufacture final native events,
				// EOF, producer drain, or a successful original operation.
				r.Capture.State, r.Capture.ProofRef, r.Capture.UpdatedAt = "closed", proof, store.Now()
				docs = append(docs, store.Doc{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: prep.WorkspaceID, Value: r, Expected: &cr})
				data = captureGap(r, "android_executor_retired_with_unconfirmed_capture")
				data["captureSourceRetired"], data["proofRef"], data["replacementId"] = true, proof, scope.ReplacementID
			}
		}
		if err == nil {
			fact.ProofRef = proof
			docs = append(docs, store.Doc{Kind: "capture_executor_retirement", ID: scope.ReplacementID, Workspace: prep.WorkspaceID, Value: fact, Expected: &fr})
			event := "network.capture_executor_retired"
			if data["captureSourceRetired"] == true {
				event = "network.capture_gap"
			}
			err = n.DB.Batch(ctx, docs, event, r.Capture.BindingID, data)
		}
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	return n.CloseSession(ctx, prep.WorkspaceID, r.Capture.SessionID)
}

func sourceRetirementComplete(r harmonyCaptureRecord) bool {
	proof := r.Result.AdmissionProof
	return r.SourceRetirement != nil && r.SourceRetirement.Proof != nil &&
		!r.Pending && r.Result.State == "closed" && r.Result.TunClosed && r.Result.ProducersRetired && r.Result.SystemConsent != nil &&
		proof != nil && proof.Basis == "source_terminated_and_generation_fenced" && proof.SourceTermination != nil &&
		captureHash(*proof.SourceTermination) == captureHash(*r.SourceRetirement.Proof) && proof.Generation == r.Plan.Owner.Generation && proof.PlanHash == r.Plan.PlanHash && proof.StopRequestID == r.StopRequestID &&
		r.LastKind == "source_retirement" && r.LastRequestID == r.SourceRetirement.RequestID && r.Result.Operation.Kind == "source_retirement" && r.Result.Operation.RequestID == r.SourceRetirement.RequestID && r.Result.Operation.State == "completed"
}

func (s *HarmonyCaptureService) updateSource(ctx context.Context, workspace, id, request string, change func(*harmonyCaptureRecord) error) (harmonyCaptureRecord, error) {
	unlock := s.lock(id)
	defer unlock()
	r, rev, err := s.record(ctx, workspace, id)
	if err != nil {
		return r, err
	}
	if r.SourceRetirement == nil || r.SourceRetirement.RequestID != request {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	if err = change(&r); err != nil {
		return r, err
	}
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	err = s.n.DB.Batch(persist, []store.Doc{{Kind: "harmony_capture", ID: id, Workspace: workspace, Expected: &rev, Value: r}}, "network.capture_source_retirement", r.BindingID, harmonyCaptureEvent(r))
	return r, err
}

func (n *Netplane) BeforePreparationClose(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device, authorization *providers.SourceRetirementAuthorization) error {
	if device.Platform == "android" && n.AndroidCapture != nil {
		var owner androidCaptureOwner
		_, err := n.DB.Get(ctx, "android_capture_owner", device.DeviceID, &owner)
		if errors.Is(err, store.ErrNotFound) || err == nil && owner.CaptureID == "" {
			return nil
		}
		if err != nil {
			return err
		}
		r, _, err := n.AndroidCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
		if err != nil || r.Capture.State == "closed" {
			return err
		}
		if prep.PreparationID != r.Capture.Owner.PreparationID || prep.DeviceID != device.DeviceID || device.DeviceID != r.Device.DeviceID || device.PreparationID != prep.PreparationID || r.Device.Platform != "android" || device.PlatformIdentityRef != r.Device.PlatformIdentityRef || device.Kind != r.Device.Kind || device.SessionID == "" || device.SessionID != r.Device.SessionID || device.BootIdentity == "" || device.BootIdentity != r.Device.BootIdentity {
			return errors.New("ANDROID_CAPTURE_CLEANUP_OWNER_CHANGED")
		}
		reattacher, ok := n.AndroidCapture.config.Adapter.(interface {
			Reattach(context.Context, contracts.Device, contracts.PreparationRecord) (contracts.Device, error)
		})
		if !ok {
			return errors.New("ANDROID_CAPTURE_CLEANUP_CARRIER_UNAVAILABLE")
		}
		// The caller already owns preparation closure and has fenced inputs.
		// Restore only this same executor's carrier before reading/stopping its
		// capture: public Reattach requires completed, while this record may
		// already be closing. Never publish this temporary binding as ready.
		attached, err := reattacher.Reattach(ctx, device, prep)
		if err != nil {
			return err
		}
		if attached.DeviceID != device.DeviceID || attached.Platform != device.Platform || attached.Kind != device.Kind || attached.PreparationID != prep.PreparationID || attached.PlatformIdentityRef != device.PlatformIdentityRef || attached.SessionID != device.SessionID || attached.BootIdentity != device.BootIdentity {
			return errors.New("ANDROID_CAPTURE_CLEANUP_OWNER_CHANGED")
		}
		return n.AndroidCapture.closeCapture(ctx, r)
	}
	if device.Platform != "harmony" || n.HarmonyCapture == nil {
		return nil
	}
	var owner harmonyCaptureOwner
	_, err := n.DB.Get(ctx, "harmony_capture_owner", device.DeviceID, &owner)
	if errors.Is(err, store.ErrNotFound) || err == nil && owner.CaptureID == "" {
		return nil
	}
	if err != nil {
		return err
	}
	r, _, err := n.HarmonyCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
	if err != nil {
		return err
	}
	if r.Closed {
		return nil
	}
	if prep.DeviceID != r.Device.DeviceID || device.PlatformIdentityRef != r.Device.PlatformIdentityRef || device.BootIdentity == "" || device.BootIdentity != r.Device.BootIdentity {
		return errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
	}
	if authorization == nil {
		cleanup := context.WithValue(ctx, preparationCaptureObservationKey{}, preparationCaptureObservation{Record: prep, Device: device})
		return n.HarmonyCapture.retireCapture(cleanup, r.WorkspaceID, r.Plan.Owner.CaptureID)
	}
	q := r.SourceRetirement
	if q == nil || q.RequestID != authorization.RequestID || q.Input.PreparationID != prep.PreparationID || q.Input.ConnectionGeneration != device.ConnectionGeneration || authorization.PreparationID != q.Input.PreparationID || authorization.ConnectionGeneration != q.Input.ConnectionGeneration || authorization.SourceResourceID != q.SourceResourceID || authorization.CaptureID != r.Plan.Owner.CaptureID || authorization.Generation != r.Plan.Owner.Generation || authorization.PlanHash != r.Plan.PlanHash || authorization.StopRequestID != r.StopRequestID || authorization.SessionID != r.Plan.Owner.NetworkSessionID || authorization.WorkspaceID != r.WorkspaceID || authorization.FenceProofRef != q.FenceProofRef || q.Fence == nil {
		return errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
	}
	for _, resource := range prep.Resources {
		if resource.ResourceID == q.SourceResourceID && resource.Kind == "harmony_native_process" && resource.OwnerID == prep.PreparationID {
			return nil
		}
	}
	return errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
}

func (n *Netplane) BeforePreparationSourceClose(ctx context.Context, prep contracts.PreparationRecord, resource contracts.ResourceClosure, authorization providers.SourceRetirementAuthorization) error {
	if resource.ResourceID != authorization.SourceResourceID || resource.OwnerID != prep.PreparationID || resource.Kind != "harmony_native_process" {
		return errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
	}
	_, err := n.HarmonyCapture.updateSource(ctx, authorization.WorkspaceID, authorization.CaptureID, authorization.RequestID, func(current *harmonyCaptureRecord) error {
		q := current.SourceRetirement
		if q.Input.PreparationID != prep.PreparationID || q.SourceResourceID != resource.ResourceID || q.Fence == nil || q.FenceProofRef != authorization.FenceProofRef {
			return errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
		}
		if q.TerminationDispatched {
			return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
		}
		q.TerminationDispatched = true
		return nil
	})
	return err
}

func (n *Netplane) AfterPreparationSourceClose(ctx context.Context, prep contracts.PreparationRecord, resource contracts.ResourceClosure, authorization *providers.SourceRetirementAuthorization) error {
	if authorization == nil || resource.ResourceID != authorization.SourceResourceID {
		return nil
	}
	if resource.Status != "closed" || resource.ProofRef == "" || resource.Kind != "harmony_native_process" || resource.OwnerID != prep.PreparationID {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
	}
	current, _, err := n.HarmonyCapture.record(ctx, authorization.WorkspaceID, authorization.CaptureID)
	if err != nil {
		return err
	}
	if current.SourceRetirement == nil || current.SourceRetirement.RequestID != authorization.RequestID {
		return errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	if current.SourceRetirement.Proof != nil {
		if current.SourceRetirement.Proof.TerminationProofRef != resource.ProofRef {
			return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_CHANGED")
		}
		return n.projectSourceRetirement(ctx, current)
	}
	raw, _, release, err := n.Evidence.ReadOwned(ctx, resource.ProofRef, authorization.WorkspaceID)
	if err != nil {
		return err
	}
	defer release()
	var receipt providers.SourceTerminationReceipt
	if contracts.DecodeJSON(raw, &receipt) != nil || !receipt.ProcessExited || receipt.SourceResourceID != resource.ResourceID || receipt.PreparationID != prep.PreparationID {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
	}
	platform, err := json.Marshal(map[string]any{"scope": "system_single_vpn", "state": receipt.PlatformState, "raw": receipt.PlatformOutput, "observedAt": receipt.ObservedAt})
	if err != nil {
		return err
	}
	item, unpin, err := n.Evidence.PutPinned(ctx, authorization.WorkspaceID, "capture-platform-state", platform)
	if err != nil {
		return err
	}
	defer unpin()
	r, err := n.HarmonyCapture.updateSource(ctx, authorization.WorkspaceID, authorization.CaptureID, authorization.RequestID, func(r *harmonyCaptureRecord) error {
		q := r.SourceRetirement
		if receipt.DeviceID != r.Device.DeviceID || receipt.PlatformIdentityRef != r.Device.PlatformIdentityRef || receipt.BootIdentity != r.Device.BootIdentity || q.Fence == nil {
			return errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
		}
		proof := contracts.CaptureSourceTerminationProof{RequestID: q.RequestID, SourceResourceID: q.SourceResourceID, PreparationID: q.Input.PreparationID, ConnectionGeneration: q.Input.ConnectionGeneration, FenceSha256: q.Fence.FenceSha256, FenceProofRef: q.FenceProofRef, TerminationProofRef: resource.ProofRef, PlatformStateProofRef: item.EvidenceID}
		if q.Proof != nil {
			if q.Proof.TerminationProofRef != proof.TerminationProofRef {
				return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_CHANGED")
			}
			return nil
		}
		q.Proof = &proof
		return nil
	})
	if err != nil {
		return err
	}
	return n.projectSourceRetirement(ctx, r)
}

func (n *Netplane) projectSourceRetirement(ctx context.Context, r harmonyCaptureRecord) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	var session Session
	rev, err := n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Owner.NetworkSessionID, r.WorkspaceID, &session)
	if err != nil {
		return err
	}
	if session.Capture.Facts.NativeCaptureID != r.Plan.Owner.CaptureID {
		return errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	session.Capture.State = "closing"
	session.Capture.Facts.ErrorCode = "NETWORK_CAPTURE_SOURCE_PREPARATION_REQUIRED"
	session.State = "unresolved"
	if r.SourceRetirement != nil && r.SourceRetirement.Proof != nil {
		session.Capture.Facts.SourceTermination = r.SourceRetirement.Proof
		for _, ref := range []string{r.SourceRetirement.Proof.FenceProofRef, r.SourceRetirement.Proof.TerminationProofRef, r.SourceRetirement.Proof.PlatformStateProofRef} {
			if !slices.Contains(session.Capture.Facts.EvidenceRefs, ref) {
				session.Capture.Facts.EvidenceRefs = append(session.Capture.Facts.EvidenceRefs, ref)
			}
		}
	}
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	err = n.DB.Batch(persist, []store.Doc{{Kind: "network_session", ID: session.SessionID, Workspace: r.WorkspaceID, Expected: &rev, Value: session}}, "network.capture_source_continuation", session.SessionID, nil)
	if err == nil && n.listeners[session.SessionID] != nil {
		n.listeners[session.SessionID].session = session
	}
	return err
}

// Capture intent and Session no-admission are one durable transition. A Run
// cannot borrow the shared source after its explicit termination was admitted.
func (s *HarmonyCaptureService) admitSourceRetirement(ctx context.Context, workspace, id, sessionID, principal, requestID, source string, input contracts.NetworkCaptureSourceTerminationRequest, controller contracts.Device) (harmonyCaptureRecord, error) {
	unlock := s.lock(id)
	defer unlock()
	s.n.mu.Lock()
	defer s.n.mu.Unlock()
	r, revision, err := s.record(ctx, workspace, id)
	if err != nil || r.SourceRetirement != nil {
		return r, err
	}
	var session Session
	sr, err := s.n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
	if err != nil {
		return r, err
	}
	if r.Closed || session.Owner.Kind != "manual" || sessionPrincipal(session) != principal || session.Capture.Facts.NativeCaptureID != id || session.DeviceID != controller.DeviceID {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	var prep contracts.PreparationRecord
	pr, err := s.n.DB.GetInWorkspace(ctx, "preparation", input.PreparationID, workspace, &prep)
	if err != nil {
		return r, err
	}
	found := false
	for _, resource := range prep.Resources {
		if resource.ResourceID == source && resource.Kind == "harmony_native_process" && resource.OwnerID == prep.PreparationID && resource.DeviceID == controller.DeviceID && resource.Status != "closed" {
			found = true
		}
	}
	if !found || prep.DeviceID != controller.DeviceID || controller.PreparationID != input.PreparationID || controller.ConnectionGeneration != input.ConnectionGeneration || controller.PlatformIdentityRef != r.Device.PlatformIdentityRef || controller.BootIdentity == "" || controller.BootIdentity != r.Device.BootIdentity {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	r.SourceRetirement = &harmonySourceRetirement{RequestID: store.ID("capture_source_retirement"), CloseRequestID: requestID, FenceRequestID: store.ID("capture_source_fence"), Input: input, Controller: controller, SourceResourceID: source, OriginalResult: r.Result}
	r.Closing = true
	session.State, session.Capture.State = "unresolved", "closing"
	session.Capture.Facts.ErrorCode = "NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED"
	// A failed normal preparation close has already fenced this exact control
	// binding. Human source cleanup may still use it; new capture admission may not.
	guard := store.Doc{Kind: "device", ID: controller.DeviceID, ReadOnly: true, Check: func(raw json.RawMessage) error {
		var current contracts.Device
		if err := contracts.DecodeJSON(raw, &current); err != nil {
			return err
		}
		if current.DeviceID != controller.DeviceID || current.Platform != "harmony" || current.Kind != controller.Kind || current.PreparationID != controller.PreparationID || current.SessionID != controller.SessionID || current.ConnectionGeneration != controller.ConnectionGeneration || current.BootIdentity != controller.BootIdentity || current.PlatformIdentityRef != controller.PlatformIdentityRef || current.DebugTarget != controller.DebugTarget || current.Fenced != controller.Fenced || current.Presence.Status != "present" {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		if current.HoldID != "" || current.ActiveInputID != "" {
			return errors.New("DEVICE_BUSY")
		}
		return nil
	}}
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	err = s.n.DB.Batch(persist, []store.Doc{guard, {Kind: "preparation", ID: input.PreparationID, Workspace: workspace, ReadOnly: true, Expected: &pr}, {Kind: "harmony_capture", ID: id, Workspace: workspace, Expected: &revision, Value: r}, {Kind: "network_session", ID: sessionID, Workspace: workspace, Expected: &sr, Value: session}}, "network.capture_source_intent", r.BindingID, harmonyCaptureEvent(r))
	if err == nil && s.n.listeners[sessionID] != nil {
		s.n.listeners[sessionID].session = session
	}
	return r, err
}

func (n *Netplane) CloseSessionSource(ctx context.Context, p authz.Principal, workspace, sessionID, requestID string, input contracts.NetworkCaptureSourceTerminationRequest) error {
	if err := p.Require("network.manual", workspace, true); err != nil {
		return err
	}
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return err
	}
	if sessionPrincipal(session) != p.ID || session.Owner.Kind != "manual" {
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if isHostRouteCapture(session) {
		return errors.New("NETWORK_CAPTURE_SOURCE_UNSUPPORTED")
	}
	if session.Capture.Facts.Platform != "harmony" || n.HarmonyCapture == nil || n.CloseCaptureSource == nil || n.FenceCaptureSource == nil {
		return errors.New("NETWORK_CAPTURE_SOURCE_UNSUPPORTED")
	}
	service := n.HarmonyCapture
	id := session.Capture.Facts.NativeCaptureID
	r, _, err := service.record(ctx, workspace, id)
	if err != nil {
		return err
	}
	if r.Closed {
		return n.CloseSession(ctx, workspace, sessionID)
	}
	if r.SourceRetirement == nil {
		// Source retirement is an independent cleanup operation. An absent
		// native Stop stays absent; existing operation histories are immutable.
		if r.Plan.PlanHash == "" {
			r, err = service.status(ctx, r)
			if err != nil {
				return err
			}
			if r.Plan.PlanHash == "" {
				return errors.New("HARMONY_CAPTURE_RECONCILIATION_REQUIRED")
			}
		}
		var current contracts.Device
		if _, err = n.DB.Get(ctx, "device", r.Device.DeviceID, &current); err != nil {
			return err
		}
		if current.PreparationID != input.PreparationID || current.ConnectionGeneration != input.ConnectionGeneration || current.PlatformIdentityRef != r.Device.PlatformIdentityRef || current.BootIdentity == "" || current.BootIdentity != r.Device.BootIdentity || current.HoldID != "" || current.ActiveInputID != "" {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		var prep contracts.PreparationRecord
		if _, err = n.DB.GetInWorkspace(ctx, "preparation", input.PreparationID, workspace, &prep); err != nil {
			return err
		}
		source := ""
		for _, resource := range prep.Resources {
			if resource.Kind == "harmony_native_process" && resource.OwnerID == prep.PreparationID && resource.DeviceID == current.DeviceID && resource.Status != "closed" {
				if source != "" {
					return errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
				}
				source = resource.ResourceID
			}
		}
		if source == "" {
			return errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
		}
		current, err = n.FenceCaptureSource(ctx, workspace, current.DeviceID, input.PreparationID, input.ConnectionGeneration)
		if err != nil {
			return err
		}
		r, err = service.admitSourceRetirement(ctx, workspace, id, sessionID, p.ID, requestID, source, input, current)
		if err != nil {
			return err
		}
	}
	q := r.SourceRetirement
	if q.Input != input {
		return errors.New("NETWORK_CAPTURE_SOURCE_INTENT_CHANGED")
	}
	if sourceRetirementComplete(r) {
		// Continue the original Session's route cleanup from its durable final
		// native proof without requiring another preparation or mutation.
		return n.CloseSession(ctx, workspace, sessionID)
	}
	if q.Fence == nil {
		r, err = service.sourceFence(ctx, r)
		if err != nil {
			return err
		}
		q = r.SourceRetirement
	}
	var sourcePreparation contracts.PreparationRecord
	if _, err = n.DB.GetInWorkspace(ctx, "preparation", q.Input.PreparationID, workspace, &sourcePreparation); err != nil {
		return err
	}
	if q.Proof == nil || sourcePreparation.State != "resources_closed" {
		auth := providers.SourceRetirementAuthorization{WorkspaceID: workspace, SessionID: sessionID, CaptureID: id, Generation: r.Plan.Owner.Generation, PlanHash: r.Plan.PlanHash, StopRequestID: r.StopRequestID, RequestID: q.RequestID, PreparationID: q.Input.PreparationID, ConnectionGeneration: q.Input.ConnectionGeneration, SourceResourceID: q.SourceResourceID, FenceProofRef: q.FenceProofRef}
		_, err = n.CloseCaptureSource(ctx, workspace, q.Input.PreparationID, auth)
		if err != nil {
			return err
		}
		r, _, err = service.record(ctx, workspace, id)
		if err != nil {
			return err
		}
		q = r.SourceRetirement
	}
	if q.Proof == nil {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
	}
	var current contracts.Device
	if _, err = n.DB.Get(ctx, "device", r.Device.DeviceID, &current); err != nil {
		return err
	}
	if current.PreparationID == "" || current.PreparationID == q.Input.PreparationID || current.ConnectionGeneration == "" || current.Fenced && !q.RetirementDispatched {
		return errors.New("NETWORK_CAPTURE_SOURCE_PREPARATION_REQUIRED")
	}
	if current.PlatformIdentityRef != r.Device.PlatformIdentityRef || current.BootIdentity != r.Device.BootIdentity {
		return errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
	}
	adapter, ok := service.config.Adapter.(providers.NetworkCaptureSourceAdapter)
	if !ok {
		return errors.New("NETWORK_CAPTURE_SOURCE_UNSUPPORTED")
	}
	admitted := false
	ctx = context.WithValue(ctx, sourceCaptureObservationKey{}, q.RequestID)
	if !q.RetirementDispatched {
		result, callErr := adapter.NetworkCaptureSourceRetirement(ctx, current, r.Plan, contracts.NativeNetworkCaptureSourceRetirementRequest{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: q.RequestID, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, StopRequestID: r.StopRequestID, ControllerPreparationID: current.PreparationID, SourceTermination: *q.Proof}, func() error {
			var admissionErr error
			r, admissionErr = service.updateSource(ctx, workspace, id, q.RequestID, func(r *harmonyCaptureRecord) error {
				if r.SourceRetirement.RetirementDispatched {
					return errSourceAlreadyAdmitted
				}
				r.SourceRetirement.RetirementDispatched = true
				r.SourceRetirement.RetirementController = &current
				r.LastRequestID, r.LastKind, r.Pending = q.RequestID, "source_retirement", true
				return nil
			})
			admitted = admissionErr == nil
			return admissionErr
		})
		if errors.Is(callErr, errSourceAlreadyAdmitted) {
			r, err = service.status(ctx, r)
		} else if !admitted {
			return errors.Join(callErr, errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED"))
		} else {
			r, err = service.receive(ctx, r, result, callErr)
		}
	} else {
		r, err = service.status(ctx, r)
	}
	if err != nil {
		return err
	}
	if err = service.Close(ctx, workspace, id); err != nil {
		return err
	}
	return n.CloseSession(ctx, workspace, sessionID)
}

func (s *HarmonyCaptureService) sourceFence(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
	q := r.SourceRetirement
	adapter, ok := s.config.Adapter.(providers.NetworkCaptureSourceAdapter)
	if !ok {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_UNSUPPORTED")
	}
	if q.FenceDispatched {
		return s.observeSourceFence(ctx, r)
	}
	result, err := adapter.NetworkCaptureSourceFence(ctx, q.Controller, r.Plan, contracts.NativeNetworkCaptureSourceFenceRequest{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: q.FenceRequestID, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, StopRequestID: r.StopRequestID, ControllerPreparationID: q.Controller.PreparationID}, func() error {
		var admissionErr error
		r, admissionErr = s.updateSource(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID, q.RequestID, func(r *harmonyCaptureRecord) error {
			if r.SourceRetirement.FenceDispatched {
				return errSourceAlreadyAdmitted
			}
			r.SourceRetirement.FenceDispatched = true
			return nil
		})
		return admissionErr
	})
	if errors.Is(err, errSourceAlreadyAdmitted) {
		return s.observeSourceFence(ctx, r)
	}
	if err != nil {
		return r, err
	}
	return s.saveSourceFence(ctx, r, result)
}

func (s *HarmonyCaptureService) saveSourceFence(ctx context.Context, r harmonyCaptureRecord, result contracts.NativeNetworkCaptureSourceFenceResult) (harmonyCaptureRecord, error) {
	q := r.SourceRetirement
	if result.Owner != r.Plan.Owner || result.PlanHash != r.Plan.PlanHash || result.StopRequestID != r.StopRequestID || result.ControllerPreparationID != q.Controller.PreparationID || result.Operation.RequestID != q.FenceRequestID || result.Operation.Kind != "source_fence" || result.Operation.State != "completed" || contracts.Validate("NativeNetworkCaptureSourceFenceResult", result) != nil {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_FENCE_INVALID")
	}
	body, err := json.Marshal(result)
	if err != nil {
		return r, err
	}
	item, unpin, err := s.n.Evidence.PutPinned(ctx, r.WorkspaceID, "capture-source-fence", body)
	if err != nil {
		return r, err
	}
	defer unpin()
	return s.updateSource(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID, q.RequestID, func(r *harmonyCaptureRecord) error {
		r.SourceRetirement.Fence = &result
		r.SourceRetirement.FenceProofRef = item.EvidenceID
		return nil
	})
}

func (s *HarmonyCaptureService) observeSourceFence(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
	q := r.SourceRetirement
	ctx = context.WithValue(ctx, sourceCaptureObservationKey{}, q.RequestID)
	current, err := s.observationDevice(ctx, r)
	if err != nil {
		return r, err
	}
	status, err := s.config.Adapter.NetworkCaptureStatus(ctx, current, r.Plan, contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: q.FenceRequestID})
	if err != nil {
		return r, err
	}
	if status.Operation.RequestID != q.FenceRequestID || status.Operation.Kind != "source_fence" || status.Operation.State != "completed" {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_FENCE_UNCONFIRMED")
	}
	target, err := captureSequence(status.EventHighWatermark)
	if err != nil {
		return r, err
	}
	after := "0"
	for {
		sequence, err := captureSequence(after)
		if err != nil || sequence >= target {
			return r, errors.New("NETWORK_CAPTURE_SOURCE_FENCE_UNCONFIRMED")
		}
		request := contracts.NativeNetworkCaptureEventsRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, After: after, Limit: 100}
		page, err := s.config.Adapter.NetworkCaptureEvents(ctx, current, request)
		if err != nil {
			return r, err
		}
		if err = validateCapturePage(request, page); err != nil {
			return r, err
		}
		for _, event := range page.Events {
			sequence, err := captureSequence(event.Sequence)
			if err != nil || sequence > target {
				return r, errors.New("NETWORK_CAPTURE_SOURCE_FENCE_UNCONFIRMED")
			}
			var e struct {
				Facts struct {
					Event                   string                              `json:"event"`
					RequestID               string                              `json:"requestId"`
					Owner                   contracts.NativeNetworkCaptureOwner `json:"owner"`
					PlanHash                string                              `json:"planHash"`
					StopRequestID           string                              `json:"stopRequestId"`
					ControllerPreparationID string                              `json:"controllerPreparationId"`
					FenceSha256             string                              `json:"fenceSha256"`
					SystemConsent           contracts.CaptureSystemConsent      `json:"systemConsent"`
				} `json:"facts"`
			}
			if json.Unmarshal([]byte(event.EventJson), &e) != nil {
				return r, errors.New("NETWORK_CAPTURE_SOURCE_FENCE_INVALID")
			}
			f := e.Facts
			if f.Event == "source_generation_fenced" && f.RequestID == q.FenceRequestID {
				return s.saveSourceFence(ctx, r, contracts.NativeNetworkCaptureSourceFenceResult{ProtocolVersion: contracts.NativeProtocolVersion, Owner: f.Owner, PlanHash: f.PlanHash, StopRequestID: f.StopRequestID, ControllerPreparationID: f.ControllerPreparationID, FenceSha256: f.FenceSha256, Operation: status.Operation, EventHighWatermark: status.EventHighWatermark, SystemConsent: f.SystemConsent})
			}
		}
		if page.NextAfter == after {
			return r, errors.New("NETWORK_CAPTURE_SOURCE_FENCE_UNCONFIRMED")
		}
		after = page.NextAfter
	}
}
