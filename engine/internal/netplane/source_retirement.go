package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type harmonySourceRetirement struct {
	RequestID                 string                                           `json:"requestId"`
	CloseRequestID            string                                           `json:"closeRequestId"`
	FenceRequestID            string                                           `json:"fenceRequestId"`
	Input                     contracts.NetworkCaptureSourceTerminationRequest `json:"input"`
	Controller                contracts.Device                                 `json:"controller"`
	SourceResourceID          string                                           `json:"sourceResourceId"`
	FenceDispatched           bool                                             `json:"fenceDispatched"`
	Fence                     *contracts.NativeNetworkCaptureSourceFenceResult `json:"fence,omitempty"`
	FenceProofRef             string                                           `json:"fenceProofRef,omitempty"`
	TerminationDispatched     bool                                             `json:"terminationDispatched"`
	Proof                     *contracts.CaptureSourceTerminationProof         `json:"proof,omitempty"`
	RetirementDispatched      bool                                             `json:"retirementDispatched"`
	RetirementController      *contracts.Device                                `json:"retirementController,omitempty"`
	OriginalResult            contracts.NativeNetworkCaptureResult             `json:"originalResult"`
	Hold                      *contracts.Hold                                  `json:"hold,omitempty"`
	ControllerPreparation     *contracts.PreparationRecord                     `json:"controllerPreparation,omitempty"`
	ControllerResetDispatched bool                                             `json:"controllerResetDispatched,omitempty"`
	ControlCarriers           []harmonySourceControlCarrier                    `json:"controlCarriers,omitempty"`
	OSRetirement              *harmonySourceOSRetirement                       `json:"osRetirement,omitempty"`
	ControllerPlanReplacement *harmonyControllerPlanReplacement                `json:"controllerPlanReplacement,omitempty"`
}

// OS retirement precedes a new cleanup controller; its proof is not a native
// fence or an acknowledgement of the interrupted original operation.
type harmonySourceOSRetirement struct {
	Admitted        bool              `json:"admitted"`
	ProofRef        string            `json:"proofRef,omitempty"`
	FenceRequestID  string            `json:"fenceRequestId"`
	FenceDispatched bool              `json:"fenceDispatched"`
	FenceController *contracts.Device `json:"fenceController,omitempty"`
}

type harmonyControllerPlanReplacement struct {
	CancelledPlanHash string                                           `json:"cancelledPlanHash"`
	CancellationRef   string                                           `json:"cancellationRef"`
	Input             contracts.NetworkCaptureSourceTerminationRequest `json:"input"`
	Preparation       *contracts.PreparationRecord                     `json:"preparation,omitempty"`
}

func harmonySelectedControllerPlan(q *harmonySourceRetirement) *contracts.PreparationRecord {
	if q.ControllerPlanReplacement != nil {
		return q.ControllerPlanReplacement.Preparation
	}
	return q.ControllerPreparation
}

func harmonySelectedSourceInput(q *harmonySourceRetirement) contracts.NetworkCaptureSourceTerminationRequest {
	if q.ControllerPlanReplacement != nil {
		return q.ControllerPlanReplacement.Input
	}
	return q.Input
}

func harmonySourceInputMatches(q *harmonySourceRetirement, input contracts.NetworkCaptureSourceTerminationRequest) bool {
	return input.PreparationID == q.Input.PreparationID && input.ConnectionGeneration == q.Input.ConnectionGeneration && input == harmonySelectedSourceInput(q)
}

type harmonySourceControlCarrier struct {
	CarrierID      string                           `json:"carrierId"`
	ResourceID     string                           `json:"resourceId"`
	HostBoot       string                           `json:"hostBoot"`
	HostProcess    providers.RuntimeProcessIdentity `json:"hostProcess"`
	ObservationRef string                           `json:"observationRef,omitempty"`
	ReceiptRef     string                           `json:"receiptRef,omitempty"`
	State          string                           `json:"state"`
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
		providers.BindingString(prep, "configurationPreparationId") != r.Capture.Owner.PreparationID || prep.WorkspaceID != r.Capture.WorkspaceID || prep.DeviceID != device.DeviceID || device.PreparationID != prep.PreparationID ||
		device.DeviceID != r.Device.DeviceID || device.PlatformIdentityRef != r.Device.PlatformIdentityRef || device.Kind != r.Device.Kind || device.SessionID == "" || device.SessionID != scope.Device.SessionID || device.BootIdentity == "" || device.BootIdentity != r.Device.BootIdentity ||
		r.Ownership.Kind != "manual" {
		return errors.New("ANDROID_CAPTURE_EXECUTOR_OWNER_CHANGED")
	}
	return nil
}

// Explicit replacement fences the original manual session before trying its
// ordinary Stop. A native failure remains recorded, but cannot veto retirement
// of the precisely owned executor; ownership/storage failures still veto it.
func (n *Netplane) BeforeExecutorRetirement(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device, scope providers.ExecutorReplacementScope) error {
	if device.Platform == "harmony" {
		return n.beforeHarmonyExecutorRetirement(ctx, prep, device, scope)
	}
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
	_, gracefulErr := n.BeforePreparationClose(ctx, prep, device, nil)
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
	if device.Platform == "harmony" {
		return n.afterHarmonyExecutorRetirement(ctx, prep, device, scope, proof)
	}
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
	if q := r.SourceRetirement; q != nil {
		for _, carrier := range q.ControlCarriers {
			if carrier.State != "closed" || carrier.ReceiptRef == "" {
				return false
			}
		}
		if phase := q.OSRetirement; phase != nil && (phase.ProofRef == "" || !phase.FenceDispatched || phase.FenceController == nil || q.Fence == nil || q.Fence.Operation.RequestID != phase.FenceRequestID || q.Fence.ControllerPreparationID != phase.FenceController.PreparationID || q.Proof == nil || q.Proof.TerminationProofRef != phase.ProofRef) {
			return false
		}
	}
	proof := r.Result.AdmissionProof
	return r.SourceRetirement != nil && r.SourceRetirement.Proof != nil &&
		!r.Pending && r.Result.State == "closed" && r.Result.TunClosed && r.Result.ProducersRetired && r.Result.SystemConsent != nil &&
		proof != nil && proof.Basis == "source_terminated_and_generation_fenced" && proof.SourceTermination != nil &&
		captureHash(*proof.SourceTermination) == captureHash(*r.SourceRetirement.Proof) && proof.Generation == r.Plan.Owner.Generation && proof.PlanHash == r.Plan.PlanHash && proof.StopRequestID == r.StopRequestID &&
		r.LastKind == "source_retirement" && r.LastRequestID == r.SourceRetirement.RequestID && r.Result.Operation.Kind == "source_retirement" && r.Result.Operation.RequestID == r.SourceRetirement.RequestID && r.Result.Operation.State == "completed"
}

func (s *HarmonyCaptureService) updateSource(ctx context.Context, workspace, id, request string, change func(*harmonyCaptureRecord) error, additional ...store.Doc) (harmonyCaptureRecord, error) {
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
	nativeSource, guards, err := s.n.captureNativeSource(ctx, workspace, r.Device)
	if err != nil {
		return r, err
	}
	if nativeSource.PreparationID != r.Plan.Owner.PreparationID || nativeSource.PreparationID != r.SourceRetirement.Input.PreparationID {
		return r, errors.New("NETWORK_CAPTURE_NATIVE_SOURCE_OWNER_CHANGED")
	}
	controller := r.SourceRetirement.Controller
	if next := r.SourceRetirement.RetirementController; next != nil {
		controller = *next
		native, nextGuards, sourceErr := s.n.captureNativeSource(ctx, workspace, controller)
		if sourceErr != nil {
			return r, sourceErr
		}
		if native.PreparationID == r.Plan.Owner.PreparationID {
			return r, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		guards = append(guards, nextGuards...)
	}
	if r.SourceRetirement.Hold != nil {
		var runGuards []store.Doc
		if r.SourceRetirement.RetirementController != nil {
			runGuards, err = s.n.harmonyRunRetirementControllerGuards(ctx, r, controller)
		} else {
			runGuards, err = s.n.harmonyRunSourceGuards(ctx, r, controller)
		}
		if err != nil {
			return r, err
		}
		guards = append(guards, runGuards...)
	}
	var current contracts.Device
	_, err = s.n.DB.Get(ctx, "device", controller.DeviceID, &current)
	if err != nil {
		return r, err
	}
	expectedInput := ""
	if r.SourceRetirement.Hold != nil {
		expectedInput = controller.ActiveInputID
	}
	if current.DeviceID != controller.DeviceID || current.Platform != controller.Platform || current.Kind != controller.Kind || current.PreparationID != controller.PreparationID || current.PlatformIdentityRef != controller.PlatformIdentityRef || current.BootIdentity != controller.BootIdentity || current.SessionID != controller.SessionID || current.ConnectionGeneration != controller.ConnectionGeneration || current.DebugTarget != controller.DebugTarget || current.Fenced != controller.Fenced || current.HoldID != controller.HoldID || current.ActiveInputID != expectedInput || current.Presence.Status != "present" {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	guards = append(guards, store.DeviceBindingGuard(current))
	guards = append(guards, additional...)
	guards = append(guards, store.Doc{Kind: "harmony_capture", ID: id, Workspace: workspace, Expected: &rev, Value: r})
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	err = s.n.DB.Batch(persist, guards, "network.capture_source_retirement", r.BindingID, harmonyCaptureEvent(r))
	return r, err
}

func (n *Netplane) BeforePreparationClose(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device, authorization *providers.SourceRetirementAuthorization) (bool, error) {
	if device.Platform == "android" && n.AndroidCapture != nil {
		var owner androidCaptureOwner
		_, err := n.DB.Get(ctx, "android_capture_owner", device.DeviceID, &owner)
		if errors.Is(err, store.ErrNotFound) || err == nil && owner.CaptureID == "" {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		r, _, err := n.AndroidCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
		if err != nil || r.Capture.State == "closed" {
			return err == nil, err
		}
		configured, sourceErr := captureConfigurationSource(prep)
		if sourceErr != nil || configured != r.Capture.Owner.PreparationID || prep.DeviceID != device.DeviceID || device.DeviceID != r.Device.DeviceID || device.PreparationID != r.Device.PreparationID || r.Device.Platform != "android" || device.PlatformIdentityRef != r.Device.PlatformIdentityRef || device.Kind != r.Device.Kind || device.BootIdentity == "" || device.BootIdentity != r.Device.BootIdentity {
			return false, errors.New("ANDROID_CAPTURE_CLEANUP_OWNER_CHANGED")
		}
		if _, err := n.captureNativeOwnerGuards(ctx, r.Capture.WorkspaceID, device, r.Plan.Owner); err != nil {
			return false, err
		}
		if authorization != nil {
			err = n.authorizeAndroidSourceClose(r, prep, device, *authorization)
			return err == nil, err
		}
		// Existing Stop intents use the scoped source reader when the original
		// host transport is closed. A first Stop still requires Registry's carrier.
		ctx = context.WithValue(ctx, androidCaptureCleanupKey{}, true)
		closeErr := n.AndroidCapture.closeCapture(ctx, r)
		if closeErr == nil {
			return true, nil
		}
		current, _, readErr := n.AndroidCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
		return readErr == nil && current.Capture.State == "closed", errors.Join(closeErr, readErr)
	}

	if device.Platform != "harmony" || n.HarmonyCapture == nil {
		return true, nil
	}
	var owner harmonyCaptureOwner
	_, err := n.DB.Get(ctx, "harmony_capture_owner", device.DeviceID, &owner)
	if errors.Is(err, store.ErrNotFound) || err == nil && owner.CaptureID == "" {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	r, _, err := n.HarmonyCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
	if err != nil {
		return false, err
	}
	if r.Closed {
		return true, nil
	}
	configured, sourceErr := captureConfigurationSource(prep)
	if sourceErr != nil || configured != r.Plan.Owner.PreparationID || prep.DeviceID != r.Device.DeviceID || device.PreparationID != r.Device.PreparationID || device.PlatformIdentityRef != r.Device.PlatformIdentityRef || device.BootIdentity == "" || device.BootIdentity != r.Device.BootIdentity {
		return false, errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
	}
	if _, err := n.captureNativeOwnerGuards(ctx, r.WorkspaceID, device, r.Plan.Owner); err != nil {
		return false, err
	}
	if authorization == nil {
		cleanup := context.WithValue(ctx, preparationCaptureObservationKey{}, preparationCaptureObservation{Record: prep, Device: device})
		retireErr := n.HarmonyCapture.retireCapture(cleanup, r.WorkspaceID, r.Plan.Owner.CaptureID)
		if retireErr == nil {
			return true, nil
		}
		current, _, readErr := n.HarmonyCapture.record(cleanup, r.WorkspaceID, r.Plan.Owner.CaptureID)
		return readErr == nil && current.Closed, errors.Join(retireErr, readErr)
	}
	q := r.SourceRetirement
	if q == nil || q.RequestID != authorization.RequestID || q.Input.PreparationID != configured || q.Controller.PreparationID != device.PreparationID || q.Input.ConnectionGeneration != device.ConnectionGeneration || authorization.PreparationID != q.Input.PreparationID || authorization.ConnectionGeneration != q.Input.ConnectionGeneration || authorization.SourceResourceID != q.SourceResourceID || authorization.CaptureID != r.Plan.Owner.CaptureID || authorization.Generation != r.Plan.Owner.Generation || authorization.PlanHash != r.Plan.PlanHash || authorization.StopRequestID != r.StopRequestID || authorization.SessionID != r.Plan.Owner.NetworkSessionID || authorization.WorkspaceID != r.WorkspaceID || authorization.FenceProofRef != q.FenceProofRef || (q.Fence == nil && (!authorization.OSRetirement || q.OSRetirement == nil)) || authorization.OSRetirement != (q.OSRetirement != nil) {
		return false, errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
	}
	if q.Hold != nil {
		if authorization.HoldID != q.Hold.HoldID || authorization.RunID != q.Hold.OwnerID || device.ActiveInputID != q.Controller.ActiveInputID || !device.Fenced {
			return false, errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
		}
		if _, err := n.harmonyRunSourceGuards(ctx, r, device); err != nil {
			return false, err
		}
	}
	if prep.Kind == "wireless" {
		return true, nil // Its existing dependency closure owns the source process.
	}
	for _, resource := range prep.Resources {
		if resource.ResourceID == q.SourceResourceID && resource.Kind == "harmony_native_process" && resource.OwnerID == prep.PreparationID {
			return true, nil
		}
	}
	return false, errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
}

func (n *Netplane) BeforePreparationSourceClose(ctx context.Context, prep contracts.PreparationRecord, resource contracts.ResourceClosure, authorization providers.SourceRetirementAuthorization) error {
	if prep.BaseDevice.Platform == "android" {
		return n.admitAndroidSourceTermination(ctx, prep, resource, authorization)
	}
	if resource.ResourceID != authorization.SourceResourceID || resource.OwnerID != prep.PreparationID || resource.Kind != "harmony_native_process" {
		return errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
	}
	_, err := n.HarmonyCapture.updateSource(ctx, authorization.WorkspaceID, authorization.CaptureID, authorization.RequestID, func(current *harmonyCaptureRecord) error {
		q := current.SourceRetirement
		if q.Input.PreparationID != prep.PreparationID || q.SourceResourceID != resource.ResourceID || q.FenceProofRef != authorization.FenceProofRef {
			return errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
		}
		if q.Hold != nil && (authorization.HoldID != q.Hold.HoldID || authorization.RunID != q.Hold.OwnerID) {
			return errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
		}
		if authorization.OSRetirement {
			if q.OSRetirement == nil || q.Fence != nil || q.FenceDispatched || q.TerminationDispatched {
				return errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
			}
			q.OSRetirement.Admitted = true
			return nil
		}
		if q.Fence == nil || q.OSRetirement != nil {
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
	if prep.BaseDevice.Platform == "android" {
		return n.commitAndroidSourceTermination(ctx, prep, resource, *authorization)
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
	if q := current.SourceRetirement; q.Hold != nil && (authorization.HoldID != q.Hold.HoldID || authorization.RunID != q.Hold.OwnerID) {
		return errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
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
	if authorization.OSRetirement {
		facts := receipt.Harmony
		if current.SourceRetirement.OSRetirement == nil || !current.SourceRetirement.OSRetirement.Admitted || facts == nil || facts.Proof == "" || len(facts.Intent) == 0 || len(facts.Observation) == 0 ||
			receipt.DeviceID != current.Device.DeviceID || receipt.PlatformIdentityRef != current.Device.PlatformIdentityRef || receipt.BootIdentity != current.Device.BootIdentity || receipt.ObservedAt == "" ||
			(facts.Basis != "already_exited" && facts.Basis != "owned_os_producers_retired") {
			return errors.New("HARMONY_OS_CLOSE_PROOF_UNCONFIRMED")
		}
		_, err := n.HarmonyCapture.updateSource(ctx, authorization.WorkspaceID, authorization.CaptureID, authorization.RequestID, func(r *harmonyCaptureRecord) error {
			phase := r.SourceRetirement.OSRetirement
			if phase == nil || !phase.Admitted || (phase.ProofRef != "" && phase.ProofRef != resource.ProofRef) {
				return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_CHANGED")
			}
			phase.ProofRef = resource.ProofRef
			return nil
		})
		return err
	}
	return n.completeHarmonySourceTermination(ctx, current, receipt, resource.ProofRef)
}

func (n *Netplane) completeHarmonySourceTermination(ctx context.Context, current harmonyCaptureRecord, receipt providers.SourceTerminationReceipt, terminationRef string) error {
	workspace := current.WorkspaceID
	scope := "system_single_vpn"
	if current.SourceRetirement.OSRetirement != nil {
		scope = "owned_source"
	}
	platform, err := json.Marshal(map[string]any{"scope": scope, "state": receipt.PlatformState, "raw": receipt.PlatformOutput, "observedAt": receipt.ObservedAt})
	if err != nil {
		return err
	}
	item, unpin, err := n.Evidence.PutPinned(ctx, workspace, "capture-platform-state", platform)
	if err != nil {
		return err
	}
	defer unpin()
	r, err := n.HarmonyCapture.updateSource(ctx, workspace, current.Plan.Owner.CaptureID, current.SourceRetirement.RequestID, func(r *harmonyCaptureRecord) error {
		q := r.SourceRetirement
		if receipt.DeviceID != r.Device.DeviceID || receipt.PlatformIdentityRef != r.Device.PlatformIdentityRef || receipt.BootIdentity != r.Device.BootIdentity || q.Fence == nil || q.FenceProofRef == "" || !receipt.ProcessExited || receipt.PreparationID != q.Input.PreparationID || receipt.SourceResourceID != q.SourceResourceID {
			return errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
		}
		if q.OSRetirement != nil && (q.OSRetirement.ProofRef != terminationRef || !q.OSRetirement.FenceDispatched || q.OSRetirement.FenceController == nil || q.Fence.Operation.RequestID != q.OSRetirement.FenceRequestID || q.Fence.ControllerPreparationID != q.OSRetirement.FenceController.PreparationID) {
			return errors.New("NETWORK_CAPTURE_SOURCE_FENCE_INVALID")
		}
		proof := contracts.CaptureSourceTerminationProof{RequestID: q.RequestID, SourceResourceID: q.SourceResourceID, PreparationID: q.Input.PreparationID, ConnectionGeneration: q.Input.ConnectionGeneration, FenceSha256: q.Fence.FenceSha256, FenceProofRef: q.FenceProofRef, TerminationProofRef: terminationRef, PlatformStateProofRef: item.EvidenceID}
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
	var guards []store.Doc
	if r.SourceRetirement != nil && r.SourceRetirement.Hold != nil {
		var err error
		if r.SourceRetirement.RetirementController != nil {
			guards, err = n.harmonyRunRetirementControllerGuards(ctx, r, *r.SourceRetirement.RetirementController)
		} else {
			guards, err = n.harmonyRunSourceGuards(ctx, r, r.SourceRetirement.Controller)
		}
		if err != nil {
			return err
		}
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
	err = n.DB.Batch(persist, append(guards, store.Doc{Kind: "network_session", ID: session.SessionID, Workspace: r.WorkspaceID, Expected: &rev, Value: session}), "network.capture_source_continuation", session.SessionID, nil)
	if err == nil && n.listeners[session.SessionID] != nil {
		n.listeners[session.SessionID].session = session
	}
	return err
}

// Capture intent and Session no-admission are one durable transition. A Run
// cannot borrow the shared source after its explicit termination was admitted.
func (s *HarmonyCaptureService) admitSourceRetirement(ctx context.Context, workspace, id, sessionID, principal, requestID, source string, input contracts.NetworkCaptureSourceTerminationRequest, controller contracts.Device, hold contracts.Hold, controllerPlan *contracts.PreparationRecord) (harmonyCaptureRecord, error) {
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
	if r.Closed || sessionPrincipal(session) != principal || session.DeviceID != controller.DeviceID || hold.HoldID == "" && (session.Owner.Kind != "manual" || session.Capture.Facts.NativeCaptureID != id) || hold.HoldID != "" && (session.Owner.Kind != "run" || session.Owner.RunID != hold.OwnerID) {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	prep, sourceGuards, err := s.n.captureNativeSource(ctx, workspace, controller)
	if err != nil {
		return r, err
	}
	found := false
	for _, resource := range prep.Resources {
		if resource.ResourceID == source && resource.Kind == "harmony_native_process" && resource.OwnerID == prep.PreparationID && resource.DeviceID == controller.DeviceID && resource.Status != "closed" {
			found = true
		}
	}
	if !found || prep.DeviceID != controller.DeviceID || prep.PreparationID != input.PreparationID || input.PreparationID != r.Plan.Owner.PreparationID || controller.PreparationID != r.Device.PreparationID || controller.ConnectionGeneration != input.ConnectionGeneration || controller.PlatformIdentityRef != r.Device.PlatformIdentityRef || controller.Kind != r.Device.Kind || controller.BootIdentity == "" || controller.BootIdentity != r.Device.BootIdentity {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	r.SourceRetirement = &harmonySourceRetirement{RequestID: store.ID("capture_source_retirement"), CloseRequestID: requestID, FenceRequestID: store.ID("capture_source_fence"), Input: input, Controller: controller, SourceResourceID: source, OriginalResult: r.Result}
	if hold.HoldID != "" {
		r.SourceRetirement.Hold = &hold
		r.SourceRetirement.ControllerPreparation = controllerPlan
		guards, err := s.n.harmonyRunSourceGuards(ctx, r, controller)
		if err != nil {
			return r, err
		}
		sourceGuards = append(sourceGuards, guards...)
	}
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
		if current.HoldID != hold.HoldID || current.ActiveInputID != controller.ActiveInputID || hold.HoldID == "" && current.ActiveInputID != "" {
			return errors.New("DEVICE_BUSY")
		}
		return nil
	}}
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	docs := append(sourceGuards, guard, store.Doc{Kind: "harmony_capture", ID: id, Workspace: workspace, Expected: &revision, Value: r}, store.Doc{Kind: "network_session", ID: sessionID, Workspace: workspace, Expected: &sr, Value: session})
	err = s.n.DB.Batch(persist, docs, "network.capture_source_intent", r.BindingID, harmonyCaptureEvent(r))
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
	if sessionPrincipal(session) != p.ID {
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if (session.Capture.Facts.Platform == "android" || session.Capture.Facts.Platform == "harmony" || isIOSPacketCapture(session)) && session.Owner.Kind == "run" {
		if n.RunCaptureSourceRetirement == nil {
			return errors.New("NETWORK_CAPTURE_FINALIZATION_REQUIRED")
		}
		return n.RunCaptureSourceRetirement(ctx, p, workspace, sessionID, requestID, input)
	}
	if session.Owner.Kind != "manual" {
		return errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	if isIOSPacketCapture(session) {
		return n.closeIOSPacketSessionSource(ctx, p, session, requestID, input, contracts.Hold{})
	}
	if session.Capture.Facts.Platform == "android" {
		if input.ControllerArtifact != "" || input.ControllerTestArtifact != "" {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_SCOPE_INVALID")
		}
		if err := n.closeAndroidSessionSource(ctx, p, workspace, sessionID, requestID, input, contracts.Hold{}); err != nil {
			return err
		}
		return n.CloseSession(ctx, workspace, sessionID)
	}
	return n.closeHarmonySessionSource(ctx, p, session, requestID, input, contracts.Hold{}, nil)
}

func (n *Netplane) closeHarmonySessionSource(ctx context.Context, p authz.Principal, session Session, requestID string, input contracts.NetworkCaptureSourceTerminationRequest, hold contracts.Hold, controllerPlan *contracts.PreparationRecord) error {
	workspace, sessionID := session.WorkspaceID, session.SessionID
	if hold.HoldID == "" && (input.ControllerArtifact != "" || input.ControllerTestArtifact != "") {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_SCOPE_INVALID")
	}
	finish := func() error {
		if hold.HoldID != "" {
			_, err := n.CloseRun(ctx, workspace, sessionID, hold.DeviceID, hold.OwnerID)
			return err
		}
		return n.CloseSession(ctx, workspace, sessionID)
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
	if hold.HoldID != "" {
		n.mu.Lock()
		r, err = n.harmonyRunSourceRecordLocked(ctx, session, input, hold)
		n.mu.Unlock()
		id = r.Plan.Owner.CaptureID
	}
	if err != nil {
		return err
	}
	if r.SourceRetirement != nil {
		r, err = service.reconcileSourceControlCarriers(ctx, r)
		if err != nil {
			return err
		}
	}
	if id == "" || r.Closed {
		return finish()
	}
	if harmonyCapturePreAdmissionClosed(r) {
		if err = service.Close(ctx, workspace, id); err != nil {
			return err
		}
		return finish()
	}
	if r.SourceRetirement == nil {
		if harmonyPrepareRejectedBeforeAdmission(r) {
			if err := service.Close(ctx, workspace, id); err != nil {
				return err
			}
			return finish()
		}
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
		if current.PreparationID != r.Device.PreparationID || input.PreparationID != r.Plan.Owner.PreparationID || current.ConnectionGeneration != input.ConnectionGeneration || current.PlatformIdentityRef != r.Device.PlatformIdentityRef || current.BootIdentity == "" || current.BootIdentity != r.Device.BootIdentity || current.HoldID != hold.HoldID || current.ActiveInputID != "" && hold.HoldID == "" {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		prep, _, sourceErr := n.captureNativeSource(ctx, workspace, current)
		if sourceErr != nil {
			return sourceErr
		}
		if prep.PreparationID != input.PreparationID {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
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
		if hold.HoldID != "" {
			if input.ControllerArtifact == "" || input.ControllerTestArtifact == "" {
				return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_REQUIRED")
			}
			if controllerPlan == nil {
				return &RunCaptureSourceProductsRequired{Device: current}
			}
			if err := validateHarmonySourceControllerPlan(*controllerPlan, workspace, current, input); err != nil {
				return err
			}
		}
		current, err = n.FenceCaptureSource(ctx, workspace, current.DeviceID, current.PreparationID, input.ConnectionGeneration, hold)
		if err != nil {
			return err
		}
		r, err = service.admitSourceRetirement(ctx, workspace, id, sessionID, p.ID, requestID, source, input, current, hold, controllerPlan)
		if err != nil {
			return err
		}
	}
	q := r.SourceRetirement
	if q.Hold != nil {
		r, err = service.selectSourceControllerPlan(ctx, r, input, controllerPlan)
		if err != nil {
			return err
		}
		q = r.SourceRetirement
	}
	if !harmonySourceInputMatches(q, input) || hold.HoldID != "" && (q.Hold == nil || !sameHarmonySourceHold(*q.Hold, hold)) || hold.HoldID == "" && q.Hold != nil {
		return errors.New("NETWORK_CAPTURE_SOURCE_INTENT_CHANGED")
	}
	if sourceRetirementComplete(r) {
		// Continue the original Session's route cleanup from its durable final
		// native proof without requiring another preparation or mutation.
		return finish()
	}
	if q.OSRetirement != nil || (q.Hold != nil && q.Fence == nil && !q.FenceDispatched) {
		r, err = n.closeHarmonySourceOSFirst(ctx, r)
		if err != nil {
			return err
		}
		q = r.SourceRetirement
	} else {
		r, err = service.sourceFenceOnOwnedCarrier(ctx, r)
		if err != nil {
			return err
		}
		q = r.SourceRetirement
		var sourcePreparation contracts.PreparationRecord
		if _, err = n.DB.GetInWorkspace(ctx, "preparation", q.Input.PreparationID, workspace, &sourcePreparation); err != nil {
			return err
		}
		if q.Proof == nil || sourcePreparation.State != "resources_closed" {
			auth := providers.SourceRetirementAuthorization{WorkspaceID: workspace, SessionID: sessionID, CaptureID: id, Generation: r.Plan.Owner.Generation, PlanHash: r.Plan.PlanHash, StopRequestID: r.StopRequestID, RequestID: q.RequestID, PreparationID: q.Input.PreparationID, ConnectionGeneration: q.Input.ConnectionGeneration, SourceResourceID: q.SourceResourceID, FenceProofRef: q.FenceProofRef}
			if q.Hold != nil {
				auth.HoldID, auth.RunID = q.Hold.HoldID, q.Hold.OwnerID
			}
			_, err = n.CloseCaptureSource(ctx, workspace, q.Controller.PreparationID, auth)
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
	}
	if q.Proof == nil {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
	}
	var current contracts.Device
	if _, err = n.DB.Get(ctx, "device", r.Device.DeviceID, &current); err != nil {
		return err
	}
	controllerSource, _, sourceErr := n.captureNativeSource(ctx, workspace, current)
	if sourceErr != nil {
		return sourceErr
	}
	if q.Hold != nil {
		if controllerSource.PreparationID == q.Input.PreparationID {
			return service.admitRunSourceControllerReset(ctx, r)
		}
		if _, err := n.harmonyRunRetirementControllerGuards(ctx, r, current); err != nil {
			return err
		}
	}
	if controllerSource.PreparationID == q.Input.PreparationID || current.ConnectionGeneration == "" || current.Fenced && !q.RetirementDispatched {
		return errors.New("NETWORK_CAPTURE_SOURCE_PREPARATION_REQUIRED")
	}
	if current.PlatformIdentityRef != r.Device.PlatformIdentityRef || !harmonyRetirementBootMatches(r, current) {
		return errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
	}
	adapter, ok := service.config.Adapter.(providers.NetworkCaptureSourceAdapter)
	if !ok {
		return errors.New("NETWORK_CAPTURE_SOURCE_UNSUPPORTED")
	}
	admitted := false
	ctx = context.WithValue(ctx, sourceCaptureObservationKey{}, q.RequestID)
	if !q.RetirementDispatched {
		result, callErr := adapter.NetworkCaptureSourceRetirement(ctx, current, r.Plan, contracts.NativeNetworkCaptureSourceRetirementRequest{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: q.RequestID, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, StopRequestID: r.StopRequestID, ControllerPreparationID: controllerSource.PreparationID, SourceTermination: *q.Proof}, func() error {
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
	return finish()
}

func sameHarmonyRetirementController(a, b contracts.Device) bool {
	return a.DeviceID == b.DeviceID && a.Platform == b.Platform && a.Kind == b.Kind && a.PlatformIdentityRef == b.PlatformIdentityRef && a.PreparationID == b.PreparationID && a.ConnectionGeneration == b.ConnectionGeneration && a.SessionID == b.SessionID && a.BootIdentity != "" && a.BootIdentity == b.BootIdentity && a.DebugTarget == b.DebugTarget && a.HoldID == b.HoldID && a.Epoch == b.Epoch && a.ActiveInputID == b.ActiveInputID && a.Fenced == b.Fenced
}

func harmonyRetirementBootMatches(r harmonyCaptureRecord, current contracts.Device) bool {
	q := r.SourceRetirement
	if q != nil && q.OSRetirement != nil {
		phase := q.OSRetirement
		return phase.Admitted && phase.ProofRef != "" && phase.FenceController != nil && sameHarmonyRetirementController(*phase.FenceController, current)
	}
	return current.BootIdentity == r.Device.BootIdentity
}

// The OS phase owns its own fence identity; the original request is never
// rewritten or replayed through a different native controller.
func harmonyFenceRequestID(q *harmonySourceRetirement) string {
	if q.OSRetirement != nil {
		return q.OSRetirement.FenceRequestID
	}
	return q.FenceRequestID
}
func harmonyFenceController(q *harmonySourceRetirement) contracts.Device {
	if q.OSRetirement != nil && q.OSRetirement.FenceController != nil {
		return *q.OSRetirement.FenceController
	}
	return q.Controller
}
func harmonyFencePreparationID(q *harmonySourceRetirement) string {
	if q.OSRetirement != nil && q.OSRetirement.FenceController != nil {
		return q.OSRetirement.FenceController.PreparationID
	}
	return q.Input.PreparationID
}
func harmonyFenceDispatched(q *harmonySourceRetirement) bool {
	if q.OSRetirement != nil {
		return q.OSRetirement.FenceDispatched
	}
	return q.FenceDispatched
}

func (n *Netplane) closeHarmonySourceOSFirst(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
	s := n.HarmonyCapture
	q := r.SourceRetirement
	if q == nil || q.Hold == nil {
		return r, errors.New("HARMONY_OS_CLOSE_AUTHORITY_REQUIRED")
	}
	var err error
	if q.OSRetirement == nil {
		r, err = s.updateSource(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID, q.RequestID, func(current *harmonyCaptureRecord) error {
			phase := current.SourceRetirement
			if phase.Hold == nil || phase.Fence != nil || phase.FenceDispatched || phase.TerminationDispatched || phase.Proof != nil || phase.ControllerResetDispatched {
				return errors.New("HARMONY_OS_CLOSE_AUTHORITY_REQUIRED")
			}
			for _, carrier := range phase.ControlCarriers {
				if carrier.State != "closed" || carrier.ReceiptRef == "" {
					return errors.New("HARMONY_SOURCE_CARRIER_CLOSURE_UNCONFIRMED")
				}
			}
			phase.OSRetirement = &harmonySourceOSRetirement{FenceRequestID: store.ID("capture_source_os_fence")}
			return nil
		})
		if err != nil {
			return r, err
		}
		q = r.SourceRetirement
	}
	// Complete original preparation closure before resetting its execution
	// session, including transport, launcher, installation and private producers.
	var original contracts.PreparationRecord
	if _, err = n.DB.GetInWorkspace(ctx, "preparation", q.Controller.PreparationID, r.WorkspaceID, &original); err != nil {
		return r, err
	}
	if q.OSRetirement.ProofRef == "" || original.State != "resources_closed" {
		auth := providers.SourceRetirementAuthorization{WorkspaceID: r.WorkspaceID, SessionID: r.Plan.Owner.NetworkSessionID, CaptureID: r.Plan.Owner.CaptureID, Generation: r.Plan.Owner.Generation, PlanHash: r.Plan.PlanHash, StopRequestID: r.StopRequestID, RequestID: q.RequestID, PreparationID: q.Input.PreparationID, ConnectionGeneration: q.Input.ConnectionGeneration, SourceResourceID: q.SourceResourceID, OSRetirement: true, HoldID: q.Hold.HoldID, RunID: q.Hold.OwnerID}
		if _, err = n.CloseCaptureSource(ctx, r.WorkspaceID, q.Controller.PreparationID, auth); err != nil {
			return r, err
		}
		r, _, err = s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
		if err != nil {
			return r, err
		}
		q = r.SourceRetirement
	}
	if q.OSRetirement.ProofRef == "" {
		return r, errors.New("HARMONY_OS_CLOSE_PROOF_UNCONFIRMED")
	}
	var current contracts.Device
	if _, err = n.DB.Get(ctx, "device", r.Device.DeviceID, &current); err != nil {
		return r, err
	}
	if current.PreparationID == q.Controller.PreparationID {
		return r, s.admitRunSourceControllerReset(ctx, r)
	}
	if _, err = n.harmonyRunRetirementControllerGuards(ctx, r, current); err != nil {
		return r, err
	}
	if current.BootIdentity == "" || current.PlatformIdentityRef != r.Device.PlatformIdentityRef {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_IDENTITY_CHANGED")
	}
	if q.OSRetirement.FenceController == nil {
		r, err = s.updateSource(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID, q.RequestID, func(record *harmonyCaptureRecord) error {
			phase := record.SourceRetirement.OSRetirement
			if phase == nil || phase.ProofRef == "" || phase.FenceDispatched || phase.FenceController != nil || record.SourceRetirement.FenceDispatched {
				return errors.New("NETWORK_CAPTURE_SOURCE_FENCE_INVALID")
			}
			phase.FenceController = &current
			record.SourceRetirement.RetirementController = &current
			return nil
		})
		if err != nil {
			return r, err
		}
		q = r.SourceRetirement
	}
	ctx = context.WithValue(ctx, sourceCaptureObservationKey{}, q.RequestID)
	if q.Fence == nil {
		r, err = s.sourceFence(ctx, r)
		if err != nil {
			return r, err
		}
		q = r.SourceRetirement
	}
	if q.Proof == nil {
		raw, _, release, readErr := n.Evidence.ReadOwned(ctx, q.OSRetirement.ProofRef, r.WorkspaceID)
		if readErr != nil {
			return r, readErr
		}
		defer release()
		var receipt providers.SourceTerminationReceipt
		if contracts.DecodeJSON(raw, &receipt) != nil || receipt.Harmony == nil {
			return r, errors.New("HARMONY_OS_CLOSE_PROOF_UNCONFIRMED")
		}
		if err = n.completeHarmonySourceTermination(ctx, r, receipt, q.OSRetirement.ProofRef); err != nil {
			return r, err
		}
		r, _, err = s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
	}
	return r, err
}

func (s *HarmonyCaptureService) sourceFence(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
	q := r.SourceRetirement
	adapter, ok := s.config.Adapter.(providers.NetworkCaptureSourceAdapter)
	if !ok {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_UNSUPPORTED")
	}
	if q.OSRetirement != nil && (q.OSRetirement.ProofRef == "" || q.OSRetirement.FenceController == nil || q.OSRetirement.FenceRequestID == "") {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_FENCE_INVALID")
	}
	if harmonyFenceDispatched(q) {
		return s.observeSourceFence(ctx, r)
	}
	result, err := adapter.NetworkCaptureSourceFence(ctx, harmonyFenceController(q), r.Plan, contracts.NativeNetworkCaptureSourceFenceRequest{ProtocolVersion: contracts.NativeProtocolVersion, RequestID: harmonyFenceRequestID(q), Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash, StopRequestID: r.StopRequestID, ControllerPreparationID: harmonyFencePreparationID(q)}, func() error {
		var admissionErr error
		r, admissionErr = s.updateSource(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID, q.RequestID, func(r *harmonyCaptureRecord) error {
			if harmonyFenceDispatched(r.SourceRetirement) {
				return errSourceAlreadyAdmitted
			}
			if phase := r.SourceRetirement.OSRetirement; phase != nil {
				phase.FenceDispatched = true
			} else {
				r.SourceRetirement.FenceDispatched = true
			}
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

func sourceControlCarrierResource(r harmonyCaptureRecord, phase harmonySourceControlCarrier) contracts.ResourceClosure {
	return contracts.ResourceClosure{ResourceID: phase.ResourceID, Kind: "capture_source_control_carrier", OwnerScope: "network_session",
		OwnerID: r.Plan.Owner.NetworkSessionID, DeviceID: r.Device.DeviceID, Critical: true, Status: "pending",
		Metadata: map[string]any{"carrierId": phase.CarrierID, "sourceRequestId": r.SourceRetirement.RequestID,
			"preparationId": r.SourceRetirement.Input.PreparationID, "captureId": r.Plan.Owner.CaptureID}}
}

func (s *HarmonyCaptureService) closeSourceControlCarrier(ctx context.Context, r harmonyCaptureRecord, phase harmonySourceControlCarrier, receipt any, closed bool) (harmonyCaptureRecord, error) {
	persist, cancel := capturePersistence(context.WithoutCancel(ctx))
	defer cancel()
	var resource contracts.ResourceClosure
	revision, err := s.n.DB.GetInWorkspace(persist, "closure", phase.ResourceID, r.WorkspaceID, &resource)
	if err != nil {
		return r, err
	}
	want := sourceControlCarrierResource(r, phase)
	if resource.ResourceID != want.ResourceID || resource.OwnerID != want.OwnerID || resource.OwnerScope != want.OwnerScope ||
		resource.DeviceID != want.DeviceID || resource.Kind != want.Kind || captureHash(resource.Metadata) != captureHash(want.Metadata) {
		return r, errors.New("HARMONY_SOURCE_CARRIER_OWNER_CHANGED")
	}
	if resource.Status == "closed" {
		return r, nil
	}
	body, err := json.Marshal(map[string]any{"carrier": phase, "receipt": receipt, "hostCarrierClosed": closed})
	if err != nil {
		return r, err
	}
	item, release, err := s.n.Evidence.PutPinned(persist, r.WorkspaceID, "capture-source-control-carrier-close", body)
	if err != nil {
		return r, err
	}
	defer release()
	resource.Status, resource.Reason = "unresolved", "private host carrier closure unconfirmed; original native source result unchanged"
	if closed {
		resource.Status, resource.ProofRef, resource.Reason = "closed", item.EvidenceID, "private host carrier joined; no native termination is asserted"
	}
	return s.updateSource(persist, r.WorkspaceID, r.Plan.Owner.CaptureID, r.SourceRetirement.RequestID, func(current *harmonyCaptureRecord) error {
		for i := range current.SourceRetirement.ControlCarriers {
			p := &current.SourceRetirement.ControlCarriers[i]
			if p.CarrierID == phase.CarrierID && p.ResourceID == phase.ResourceID {
				p.State, p.ReceiptRef = resource.Status, item.EvidenceID
				return nil
			}
		}
		return errors.New("HARMONY_SOURCE_CARRIER_OWNER_CHANGED")
	}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: r.WorkspaceID, Expected: &revision, Value: resource})
}

func (s *HarmonyCaptureService) reconcileSourceControlCarriers(ctx context.Context, r harmonyCaptureRecord) (harmonyCaptureRecord, error) {
	// A previous host's death closes only its local carrier. It does not settle
	// the original fence, whose durable dispatch flag is still authoritative.
	for _, phase := range r.SourceRetirement.ControlCarriers {
		var resource contracts.ResourceClosure
		if _, err := s.n.DB.GetInWorkspace(ctx, "closure", phase.ResourceID, r.WorkspaceID, &resource); err != nil {
			return r, err
		}
		want := sourceControlCarrierResource(r, phase)
		if resource.ResourceID != want.ResourceID || resource.Kind != want.Kind || resource.OwnerScope != want.OwnerScope ||
			resource.OwnerID != want.OwnerID || resource.DeviceID != want.DeviceID || captureHash(resource.Metadata) != captureHash(want.Metadata) {
			return r, errors.New("HARMONY_SOURCE_CARRIER_OWNER_CHANGED")
		}
		if phase.State == "closed" && phase.ReceiptRef != "" && resource.Status == "closed" && resource.ProofRef == phase.ReceiptRef {
			continue
		}
		boot, err := providers.ReadHostRuntimeBoot()
		if err != nil {
			return r, err
		}
		identity, alive, inspectErr := providers.ReadRuntimeProcess(phase.HostProcess.PID)
		if inspectErr != nil {
			return r, inspectErr
		}
		if boot == phase.HostBoot && alive && identity == phase.HostProcess {
			return r, errors.New("HARMONY_SOURCE_CARRIER_CLOSURE_UNCONFIRMED")
		}
		r, err = s.closeSourceControlCarrier(ctx, r, phase, map[string]any{"basis": "original_host_process_exited", "observedHostBoot": boot, "observedProcess": identity, "processPresent": alive}, true)
		if err != nil {
			return r, err
		}
	}
	return r, nil
}

func (s *HarmonyCaptureService) sourceFenceOnOwnedCarrier(ctx context.Context, r harmonyCaptureRecord) (result harmonyCaptureRecord, resultErr error) {
	r, err := s.reconcileSourceControlCarriers(ctx, r)
	if err != nil || r.SourceRetirement.Fence != nil {
		return r, err
	}
	adapter, ok := s.config.Adapter.(providers.NetworkCaptureSourceCarrierProvider)
	if !ok {
		return r, errors.New("HARMONY_SOURCE_CARRIER_UNAVAILABLE")
	}
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return r, err
	}
	n := s.n
	n.mu.Lock()
	if n.captureObserversDraining || n.shuttingDown {
		n.mu.Unlock()
		return r, errors.New("NETWORK_CAPTURE_OBSERVER_ADMISSION_CLOSED")
	}
	scoped, cancel := context.WithCancel(ctx)
	observation := &androidCaptureObservation{workspace: r.WorkspaceID, captureID: r.Plan.Owner.CaptureID, cancel: cancel, done: make(chan struct{})}
	if n.captureObservers == nil {
		n.captureObservers = make(map[*androidCaptureObservation]struct{})
	}
	n.captureObservers[observation] = struct{}{}
	n.mu.Unlock()
	var hostErr error
	defer func() {
		cancel()
		n.mu.Lock()
		observation.err = hostErr
		if hostErr == nil {
			delete(n.captureObservers, observation)
		}
		close(observation.done)
		n.mu.Unlock()
	}()
	identity, alive, err := providers.ReadRuntimeProcess(os.Getpid())
	if err != nil || !alive {
		return r, errors.Join(err, errors.New("HARMONY_SOURCE_CARRIER_HOST_UNCONFIRMED"))
	}
	phase := harmonySourceControlCarrier{CarrierID: store.ID("source_control_carrier"), HostBoot: boot, HostProcess: identity, State: "pending"}
	phase.ResourceID = phase.CarrierID + ":control"
	resource := sourceControlCarrierResource(r, phase)
	r, err = s.updateSource(scoped, r.WorkspaceID, r.Plan.Owner.CaptureID, r.SourceRetirement.RequestID, func(current *harmonyCaptureRecord) error {
		if current.SourceRetirement.Fence != nil {
			return errors.New("NETWORK_CAPTURE_SOURCE_ALREADY_ADMITTED")
		}
		for _, previous := range current.SourceRetirement.ControlCarriers {
			if previous.State != "closed" {
				return errors.New("HARMONY_SOURCE_CARRIER_CLOSURE_UNCONFIRMED")
			}
		}
		current.SourceRetirement.ControlCarriers = append(current.SourceRetirement.ControlCarriers, phase)
		return nil
	}, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: r.WorkspaceID, CreateOnly: true, Value: resource})
	if err != nil {
		return r, err
	}
	var source contracts.PreparationRecord
	if _, err = s.n.DB.GetInWorkspace(scoped, "preparation", r.SourceRetirement.Input.PreparationID, r.WorkspaceID, &source); err != nil {
		closed, closeErr := s.closeSourceControlCarrier(scoped, r, phase, map[string]any{"basis": "host_carrier_not_opened"}, true)
		hostErr = closeErr
		return closed, errors.Join(err, closeErr)
	}
	q := r.SourceRetirement
	authorization := providers.NetworkCaptureSourceCarrierAuthorization{CarrierID: phase.CarrierID, RequestID: q.RequestID,
		FenceRequestID: q.FenceRequestID, SourceResourceID: q.SourceResourceID, Owner: r.Plan.Owner, PlanHash: r.Plan.PlanHash}
	receipt, callErr := adapter.WithNetworkCaptureSourceCarrier(scoped, q.Controller, source, r.Plan, authorization,
		func(fact providers.NetworkCaptureSourceCarrierObservation) error {
			body, marshalErr := json.Marshal(fact)
			if marshalErr != nil {
				return marshalErr
			}
			item, release, evidenceErr := s.n.Evidence.PutPinned(scoped, r.WorkspaceID, "capture-source-control-carrier-observation", body)
			if evidenceErr != nil {
				return evidenceErr
			}
			defer release()
			var admissionErr error
			r, admissionErr = s.updateSource(scoped, r.WorkspaceID, r.Plan.Owner.CaptureID, q.RequestID, func(current *harmonyCaptureRecord) error {
				for i := range current.SourceRetirement.ControlCarriers {
					p := &current.SourceRetirement.ControlCarriers[i]
					if p.CarrierID == phase.CarrierID && p.State == "pending" {
						p.ObservationRef = item.EvidenceID
						return nil
					}
				}
				return errors.New("HARMONY_SOURCE_CARRIER_OWNER_CHANGED")
			})
			return admissionErr
		}, func(carrierContext context.Context) error {
			var fenceErr error
			r, fenceErr = s.sourceFence(carrierContext, r)
			return fenceErr
		})
	closed := receipt.CarrierID == phase.CarrierID && receipt.Closed
	if !closed {
		hostErr = errors.New("HARMONY_SOURCE_CARRIER_CLOSURE_UNCONFIRMED")
	}
	r, err = s.closeSourceControlCarrier(scoped, r, phase, receipt, closed)
	hostErr = errors.Join(hostErr, err)
	return r, errors.Join(callErr, hostErr)
}

func (s *HarmonyCaptureService) saveSourceFence(ctx context.Context, r harmonyCaptureRecord, result contracts.NativeNetworkCaptureSourceFenceResult) (harmonyCaptureRecord, error) {
	q := r.SourceRetirement
	if result.Owner != r.Plan.Owner || result.PlanHash != r.Plan.PlanHash || result.StopRequestID != r.StopRequestID || result.ControllerPreparationID != harmonyFencePreparationID(q) || result.Operation.RequestID != harmonyFenceRequestID(q) || result.Operation.Kind != "source_fence" || result.Operation.State != "completed" || contracts.Validate("NativeNetworkCaptureSourceFenceResult", result) != nil {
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
	status, err := s.config.Adapter.NetworkCaptureStatus(ctx, current, r.Plan, contracts.NativeNetworkCaptureStatusRequest{ProtocolVersion: contracts.NativeProtocolVersion, Owner: r.Plan.Owner, RequestID: harmonyFenceRequestID(q)})
	if err != nil {
		return r, err
	}
	if status.Operation.RequestID != harmonyFenceRequestID(q) || status.Operation.Kind != "source_fence" || status.Operation.State != "completed" {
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
			if f.Event == "source_generation_fenced" && f.RequestID == harmonyFenceRequestID(q) {
				return s.saveSourceFence(ctx, r, contracts.NativeNetworkCaptureSourceFenceResult{ProtocolVersion: contracts.NativeProtocolVersion, Owner: f.Owner, PlanHash: f.PlanHash, StopRequestID: f.StopRequestID, ControllerPreparationID: f.ControllerPreparationID, FenceSha256: f.FenceSha256, Operation: status.Operation, EventHighWatermark: status.EventHighWatermark, SystemConsent: f.SystemConsent})
			}
		}
		if page.NextAfter == after {
			return r, errors.New("NETWORK_CAPTURE_SOURCE_FENCE_UNCONFIRMED")
		}
		after = page.NextAfter
	}
}

// Android's platform proof is independent of its original native operation.
// There is no native generation-fence or replacement-controller receipt here.
type androidSourceRetirement struct {
	RequestID             string                                           `json:"requestId"`
	Input                 contracts.NetworkCaptureSourceTerminationRequest `json:"input"`
	Controller            contracts.Device                                 `json:"controller"`
	SourceResourceID      string                                           `json:"sourceResourceId"`
	Hold                  contracts.Hold                                   `json:"hold"`
	TerminationDispatched bool                                             `json:"terminationDispatched"`
	ProofRef              string                                           `json:"proofRef,omitempty"`
	ProofBasis            string                                           `json:"proofBasis,omitempty"`
}

func androidSourceRetirementComplete(r androidCaptureRecord) bool {
	q := r.SourceRetirement
	return q != nil && (q.ProofBasis == "force_stopped" && q.TerminationDispatched || q.ProofBasis == "already_exited" && !q.TerminationDispatched) && q.ProofRef != "" && q.ProofRef == r.Capture.ProofRef && r.Capture.State == "closed" && q.Input.PreparationID == r.Capture.Owner.PreparationID && q.Input.ConnectionGeneration == q.Controller.ConnectionGeneration && q.Controller.BootIdentity == r.Device.BootIdentity
}

// RunCaptureSourceControllerRequired is internal progress under the existing
// run finalization gate. ResetAdmitted grants this caller the one reset; a lost
// result may only be recovered from the original durable preparation facts.
type RunCaptureSourceProductsRequired struct{ Device contracts.Device }

func (*RunCaptureSourceProductsRequired) Error() string {
	return "NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_REQUIRED"
}

type RunCaptureSourceControllerRequired struct {
	Preparation   contracts.PreparationRecord
	Device        contracts.Device
	ResetAdmitted bool
	ResumeOnly    bool
}

// Cancellation is a separate fact about an unstarted product plan, never a
// migration of the admitted source. CreateOnly claims its terminal preparation
// and each planned closure atomically; any actual prior claim rejects it.
func (s *HarmonyCaptureService) cancelUnstartedControllerPlan(ctx context.Context, r harmonyCaptureRecord, input contracts.NetworkCaptureSourceTerminationRequest) (harmonyCaptureRecord, error) {
	current, revision, err := s.record(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID)
	if err != nil {
		return r, err
	}
	q := current.SourceRetirement
	if q == nil || q.RequestID != r.SourceRetirement.RequestID || q.Hold == nil || q.ControllerResetDispatched ||
		q.ControllerPreparation == nil || q.ControllerPlanReplacement != nil || input.PreparationID != q.Input.PreparationID ||
		input.ConnectionGeneration != q.Input.ConnectionGeneration || input.ControllerArtifact == "" || input.ControllerTestArtifact == "" ||
		providers.Parameter(*q.ControllerPreparation, "captureSourceControllerHash") == contracts.NativeSourceHashes["harmony"] {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_CANCELLATION_DENIED")
	}
	plan := *q.ControllerPreparation
	if err := lifecycle.Validate(plan); err != nil {
		return r, err
	}
	planHash := captureHash(plan)
	body, err := json.Marshal(map[string]any{"basis": "cancelled_before_dispatch", "sourceRequestId": q.RequestID,
		"sourceRevision": revision, "originalPlanHash": planHash, "originalPlan": plan,
		"controllerResetDispatched": false, "currentCandidate": input})
	if err != nil {
		return r, err
	}
	item, release, err := s.n.Evidence.PutPinned(ctx, r.WorkspaceID, "capture-source-controller-plan-cancellation", body)
	if err != nil {
		return r, err
	}
	defer release()
	cancelled := plan
	cancelled.State, cancelled.ErrorCode, cancelled.UpdatedAt = "resources_closed", "SOURCE_CONTROLLER_PLAN_CANCELLED_BEFORE_DISPATCH", store.Now()
	cancelled.Resources = append([]contracts.ResourceClosure(nil), plan.Resources...)
	docs := []store.Doc{{Kind: "harmony_capture", ID: current.Plan.Owner.CaptureID, Workspace: current.WorkspaceID, ReadOnly: true, Expected: &revision}}
	for i := range cancelled.Resources {
		resource := &cancelled.Resources[i]
		resource.Status, resource.ProofRef, resource.Reason = "closed", item.EvidenceID, "not_dispatched: controller product plan cancelled before its preparation was claimed"
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: current.WorkspaceID, CreateOnly: true, Value: *resource})
	}
	docs = append(docs, store.Doc{Kind: "preparation", ID: cancelled.PreparationID, Workspace: current.WorkspaceID, CreateOnly: true, Value: cancelled})
	return s.updateSource(ctx, current.WorkspaceID, current.Plan.Owner.CaptureID, q.RequestID, func(fresh *harmonyCaptureRecord) error {
		actual := fresh.SourceRetirement
		if actual.ControllerResetDispatched || actual.ControllerPlanReplacement != nil || actual.ControllerPreparation == nil || captureHash(*actual.ControllerPreparation) != planHash {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_CANCELLATION_DENIED")
		}
		actual.ControllerPlanReplacement = &harmonyControllerPlanReplacement{CancelledPlanHash: planHash, CancellationRef: item.EvidenceID, Input: input}
		return nil
	}, docs...)
}

func (s *HarmonyCaptureService) selectSourceControllerPlan(ctx context.Context, r harmonyCaptureRecord, input contracts.NetworkCaptureSourceTerminationRequest, plan *contracts.PreparationRecord) (harmonyCaptureRecord, error) {
	q := r.SourceRetirement
	if q.ControllerPreparation == nil {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PLAN_REQUIRED")
	}
	if q.ControllerPlanReplacement == nil && providers.Parameter(*q.ControllerPreparation, "captureSourceControllerHash") != contracts.NativeSourceHashes["harmony"] {
		var err error
		r, err = s.cancelUnstartedControllerPlan(ctx, r, input)
		if err != nil {
			return r, err
		}
		q = r.SourceRetirement
	}
	if !harmonySourceInputMatches(q, input) {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_INTENT_CHANGED")
	}
	if q.ControllerPlanReplacement != nil && q.ControllerPlanReplacement.Preparation == nil {
		if plan == nil {
			return r, &RunCaptureSourceProductsRequired{Device: q.Controller}
		}
		if err := validateHarmonySourceControllerPlan(*plan, r.WorkspaceID, q.Controller, input); err != nil {
			return r, err
		}
		var err error
		r, err = s.updateSource(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID, q.RequestID, func(fresh *harmonyCaptureRecord) error {
			phase := fresh.SourceRetirement.ControllerPlanReplacement
			if phase == nil || phase.Preparation != nil || phase.Input != input || fresh.SourceRetirement.ControllerResetDispatched {
				return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_CHANGED")
			}
			phase.Preparation = plan
			return nil
		})
		if err != nil {
			return r, err
		}
		q = r.SourceRetirement
	}
	selected := harmonySelectedControllerPlan(q)
	if selected == nil {
		return r, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PLAN_REQUIRED")
	}
	return r, validateHarmonySourceControllerPlan(*selected, r.WorkspaceID, q.Controller, harmonySelectedSourceInput(q))
}

func (*RunCaptureSourceControllerRequired) Error() string {
	return "NETWORK_CAPTURE_SOURCE_CONTROLLER_REQUIRED"
}

func validateHarmonySourceControllerPlan(plan contracts.PreparationRecord, workspace string, controller contracts.Device, input contracts.NetworkCaptureSourceTerminationRequest) error {
	birth := plan.BaseDevice
	artifact, err := filepath.Abs(input.ControllerArtifact)
	if err != nil {
		return err
	}
	testArtifact, err := filepath.Abs(input.ControllerTestArtifact)
	if err != nil {
		return err
	}
	if input.ControllerArtifact == "" || input.ControllerTestArtifact == "" || plan.PreparationID == "" || plan.PreparationID == controller.PreparationID || plan.Kind != "executor" || plan.State != "preparing" || !plan.KeepFenced || plan.WorkspaceID != workspace || plan.DeviceID != controller.DeviceID || plan.StudioInstance == "" ||
		birth.DeviceID != controller.DeviceID || birth.Platform != "harmony" || birth.Kind != controller.Kind || birth.PreparationID != controller.PreparationID || birth.SessionID != controller.SessionID || birth.HoldID != controller.HoldID || birth.Epoch != controller.Epoch || birth.ConnectionGeneration != controller.ConnectionGeneration || birth.BootIdentity != controller.BootIdentity || birth.PlatformIdentityRef != controller.PlatformIdentityRef || birth.DebugTarget != controller.DebugTarget || birth.ActiveInputID != controller.ActiveInputID ||
		providers.Parameter(plan, "artifact") != artifact || providers.Parameter(plan, "testArtifact") != testArtifact || providers.Parameter(plan, "captureSourceControllerHash") != contracts.NativeSourceHashes["harmony"] {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PLAN_CHANGED")
	}
	var products []providers.ProductEntry
	raw, err := json.Marshal(plan.Parameters["productEntries"])
	if err != nil || contracts.DecodeJSON(raw, &products) != nil || len(products) != 2 {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_INVALID")
	}
	for i, role := range []string{"artifact.hap", "test-artifact.hap"} {
		key := "artifactHash"
		if i == 1 {
			key = "testArtifactHash"
		}
		if products[i].Path != role || products[i].Directory || products[i].Link != "" || products[i].Hash == "" || products[i].Hash != providers.Parameter(plan, key) {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_INVALID")
		}
	}
	return nil
}

func sameHarmonySourceHold(original, current contracts.Hold) bool {
	return original.HoldID != "" && original.OwnerKind == "run" && current.HoldID == original.HoldID && current.OwnerKind == "run" && current.OwnerID == original.OwnerID && current.WorkspaceID == original.WorkspaceID && current.DeviceID == original.DeviceID && current.Epoch == original.Epoch && current.PrincipalID == original.PrincipalID && (current.State == "active" || current.State == "needs_attention")
}

func (n *Netplane) harmonyRunSourceGuards(ctx context.Context, r harmonyCaptureRecord, controller contracts.Device) ([]store.Doc, error) {
	q := r.SourceRetirement
	if q == nil || q.Hold == nil {
		return nil, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	original := *q.Hold
	var hold contracts.Hold
	hr, err := n.DB.GetInWorkspace(ctx, "hold", original.HoldID, r.WorkspaceID, &hold)
	if err != nil {
		return nil, err
	}
	if !sameHarmonySourceHold(original, hold) || original.OwnerID != r.RunID || controller.HoldID != hold.HoldID || controller.Epoch != hold.Epoch || controller.SessionID != hold.SessionID || controller.DeviceID != hold.DeviceID {
		return nil, errors.New("RUN_DEVICE_OWNER_CHANGED")
	}
	var session Session
	sr, err := n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Owner.NetworkSessionID, r.WorkspaceID, &session)
	if err != nil {
		return nil, err
	}
	var run contracts.Run
	rr, err := n.DB.GetInWorkspace(ctx, "run", original.OwnerID, r.WorkspaceID, &run)
	if err != nil {
		return nil, err
	}
	if run.RunID != r.RunID || run.WorkspaceID != r.WorkspaceID || run.SealedAt == "" || !slices.Contains(run.DeviceIDs, r.Device.DeviceID) || !slices.Contains(run.AttemptIDs, r.AttemptID) || run.NetworkSessions[r.Device.DeviceID] != session.SessionID || session.Owner.Kind != "run" || session.Owner.RunID != run.RunID || session.Owner.DefinitionHash != run.DefinitionHash || sessionPrincipal(session) != r.PrincipalID || session.DeviceID != r.Device.DeviceID || original.SessionID != q.Controller.SessionID || original.Epoch != q.Controller.Epoch || original.HoldID != q.Controller.HoldID {
		return nil, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	docs := []store.Doc{{Kind: "hold", ID: hold.HoldID, Workspace: r.WorkspaceID, Expected: &hr, ReadOnly: true}, {Kind: "run", ID: run.RunID, Workspace: r.WorkspaceID, Expected: &rr, ReadOnly: true}, {Kind: "network_session", ID: session.SessionID, Workspace: r.WorkspaceID, Expected: &sr, ReadOnly: true}}
	var index struct {
		CaptureID string `json:"captureId"`
		BindingID string `json:"bindingId"`
		RunID     string `json:"runId"`
	}
	ir, err := n.DB.GetInWorkspace(ctx, "harmony_attempt_capture", r.AttemptID, r.WorkspaceID, &index)
	if err != nil {
		return nil, err
	}
	var binding contracts.Binding
	br, err := n.DB.GetInWorkspace(ctx, "binding", r.BindingID, r.WorkspaceID, &binding)
	if err != nil {
		return nil, err
	}
	var endpoint contracts.NetworkAttemptEndpoint
	er, err := n.DB.GetInWorkspace(ctx, "network_endpoint", r.EndpointID, r.WorkspaceID, &endpoint)
	if err != nil {
		return nil, err
	}
	if index.CaptureID != r.Plan.Owner.CaptureID || index.BindingID != r.BindingID || index.RunID != run.RunID || binding.BindingID != r.BindingID || binding.SessionID != session.SessionID || binding.DeviceID != controller.DeviceID || binding.OwnerScope != "run" || binding.OwnerID != run.RunID || binding.AttemptID != r.AttemptID || binding.EndpointID != r.EndpointID || endpoint.EndpointID != r.EndpointID || endpoint.RunID != run.RunID || endpoint.AttemptID != r.AttemptID || endpoint.DeviceID != controller.DeviceID || endpoint.SessionID != session.SessionID || endpoint.DefinitionHash != run.DefinitionHash || endpoint.RouteID != r.Plan.Owner.RouteID {
		return nil, errors.New("HARMONY_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	docs = append(docs, store.Doc{Kind: "harmony_attempt_capture", ID: r.AttemptID, Workspace: r.WorkspaceID, Expected: &ir, ReadOnly: true}, store.Doc{Kind: "binding", ID: r.BindingID, Workspace: r.WorkspaceID, Expected: &br, ReadOnly: true}, store.Doc{Kind: "network_endpoint", ID: r.EndpointID, Workspace: r.WorkspaceID, Expected: &er, ReadOnly: true})
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		ar, err := n.DB.GetInWorkspace(ctx, "attempt", id, r.WorkspaceID, &attempt)
		if err != nil {
			return nil, err
		}
		if attempt.AttemptID != id || attempt.RunID != run.RunID || attempt.DefinitionHash != run.DefinitionHash {
			return nil, errors.New("RUN_ATTEMPT_OWNER_CHANGED")
		}
		if attempt.DeviceID != r.Device.DeviceID {
			continue
		}
		docs = append(docs, store.Doc{Kind: "attempt", ID: id, Workspace: r.WorkspaceID, Expected: &ar, ReadOnly: true})
		for suffix, kind := range map[string]string{":operations": "attempt_operations", ":worker": "worker_context"} {
			var closure contracts.ResourceClosure
			cr, err := n.DB.GetInWorkspace(ctx, "closure", id+suffix, r.WorkspaceID, &closure)
			if err != nil {
				return nil, err
			}
			if closure.ResourceID != id+suffix || closure.OwnerScope != "attempt" || closure.OwnerID != id || closure.DeviceID != controller.DeviceID || closure.Kind != kind || closure.Status != "closed" || closure.ProofRef == "" {
				return nil, errors.New("RUN_EXECUTION_NOT_CLOSED")
			}
			docs = append(docs, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: r.WorkspaceID, Expected: &cr, ReadOnly: true})
		}
	}
	var execution contracts.ResourceClosure
	executionRevision, err := n.DB.GetInWorkspace(ctx, "closure", hold.HoldID+":execution", r.WorkspaceID, &execution)
	if err != nil {
		return nil, err
	}
	if execution.ResourceID != hold.HoldID+":execution" || execution.Kind != "device_execution" || execution.OwnerScope != "run" || execution.OwnerID != run.RunID || execution.DeviceID != controller.DeviceID || execution.Status != "closed" || execution.ProofRef == "" {
		return nil, errors.New("RUN_EXECUTION_NOT_CLOSED")
	}
	docs = append(docs, store.Doc{Kind: "closure", ID: execution.ResourceID, Workspace: r.WorkspaceID, Expected: &executionRevision, ReadOnly: true})
	state, err := n.DB.InputState(ctx, run.RunID, controller.DeviceID)
	if err != nil {
		return nil, err
	}
	if state.Pending {
		return nil, errors.New("NATIVE_INPUT_UNSETTLED")
	}
	if controller.ActiveInputID != "" {
		var input contracts.NativeInput
		ir, err := n.DB.GetInWorkspace(ctx, "input", controller.ActiveInputID, r.WorkspaceID, &input)
		if err != nil {
			return nil, err
		}
		if controller.PreparationID != q.Controller.PreparationID || controller.SessionID != q.Controller.SessionID || controller.ActiveInputID != q.Controller.ActiveInputID || input.InputID != controller.ActiveInputID || input.OwnerID != run.RunID || input.HoldID != hold.HoldID || input.DeviceID != controller.DeviceID || input.SessionID != controller.SessionID || input.Epoch != hold.Epoch || input.CertaintyMode != "native_rpc" || input.Settlement != "interrupted" || !slices.Contains(run.AttemptIDs, input.AttemptID) {
			return nil, errors.New("NATIVE_INPUT_UNSETTLED")
		}
		docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Workspace: r.WorkspaceID, Expected: &ir, ReadOnly: true})
	}
	return docs, nil
}

func (n *Netplane) harmonyRunSourceRecordLocked(ctx context.Context, session Session, input contracts.NetworkCaptureSourceTerminationRequest, hold contracts.Hold) (harmonyCaptureRecord, error) {
	var run contracts.Run
	if _, err := n.DB.GetInWorkspace(ctx, "run", hold.OwnerID, session.WorkspaceID, &run); err != nil {
		return harmonyCaptureRecord{}, err
	}
	if run.RunID != session.Owner.RunID || run.SealedAt == "" || run.DefinitionHash != session.Owner.DefinitionHash || run.NetworkSessions[session.DeviceID] != session.SessionID {
		return harmonyCaptureRecord{}, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	var selected harmonyCaptureRecord
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := n.DB.GetInWorkspace(ctx, "attempt", id, session.WorkspaceID, &attempt); err != nil {
			return selected, err
		}
		if attempt.AttemptID != id || attempt.RunID != run.RunID || attempt.DefinitionHash != run.DefinitionHash {
			return selected, errors.New("RUN_ATTEMPT_OWNER_CHANGED")
		}
		if attempt.DeviceID != session.DeviceID {
			continue
		}
		var index struct {
			CaptureID string `json:"captureId"`
			BindingID string `json:"bindingId"`
			RunID     string `json:"runId"`
		}
		_, err := n.DB.GetInWorkspace(ctx, "harmony_attempt_capture", id, session.WorkspaceID, &index)
		if errors.Is(err, store.ErrNotFound) {
			// The index and original native Prepare admission are atomic.
			continue
		}
		if err != nil {
			return selected, err
		}
		r, err := n.HarmonyCapture.attemptRecord(ctx, session.WorkspaceID, index.BindingID, id)
		if err != nil {
			return selected, err
		}
		var binding contracts.Binding
		if _, err := n.DB.GetInWorkspace(ctx, "binding", r.BindingID, session.WorkspaceID, &binding); err != nil {
			return selected, err
		}
		var endpoint contracts.NetworkAttemptEndpoint
		if _, err := n.DB.GetInWorkspace(ctx, "network_endpoint", r.EndpointID, session.WorkspaceID, &endpoint); err != nil {
			return selected, err
		}
		if index.RunID != run.RunID || r.RunID != run.RunID || r.Plan.Owner.NetworkSessionID != session.SessionID || r.Device.DeviceID != session.DeviceID || r.PrincipalID != sessionPrincipal(session) || binding.BindingID != r.BindingID || binding.SessionID != session.SessionID || binding.DeviceID != session.DeviceID || binding.OwnerScope != "run" || binding.OwnerID != run.RunID || binding.AttemptID != id || binding.EndpointID != r.EndpointID || endpoint.EndpointID != r.EndpointID || endpoint.RunID != run.RunID || endpoint.AttemptID != id || endpoint.DeviceID != session.DeviceID || endpoint.SessionID != session.SessionID || endpoint.DefinitionHash != run.DefinitionHash || endpoint.RouteID != r.Plan.Owner.RouteID {
			return selected, errors.New("HARMONY_CAPTURE_ATTEMPT_OWNER_CHANGED")
		}
		if r.Closed {
			if err := n.harmonyClosedRunSourceProof(ctx, r); err != nil {
				return selected, err
			}
			if r.SourceRetirement == nil || !harmonySourceInputMatches(r.SourceRetirement, input) {
				continue
			}
		} else if r.Plan.Owner.PreparationID != input.PreparationID {
			return selected, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		if selected.Plan.Owner.CaptureID != "" {
			return selected, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
		}
		selected = r
	}
	return selected, nil
}

func (n *Netplane) harmonyClosedRunSourceProof(ctx context.Context, r harmonyCaptureRecord) error {
	var closure contracts.ResourceClosure
	if _, err := n.DB.GetInWorkspace(ctx, "closure", harmonyCaptureResource(r).ResourceID, r.WorkspaceID, &closure); err != nil {
		return err
	}
	want := harmonyCaptureResource(r)
	if !r.Closed || r.ProofRef == "" || closure.Status != "closed" || closure.ProofRef != r.ProofRef || closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || captureHash(closure.Metadata) != captureHash(want.Metadata) {
		return errors.New("HARMONY_CAPTURE_CLOSURE_OWNER_CHANGED")
	}
	if r.LastRequestID != "" && (r.Pending || r.Result.State != "closed" || !r.Result.TunClosed || !r.Result.ProducersRetired || r.Result.SystemConsent == nil || r.EventAfter != r.EventHigh || r.EventHigh != r.Result.EventHighWatermark) {
		return errors.New("HARMONY_CAPTURE_STOP_UNCONFIRMED")
	}
	if r.SourceRetirement != nil && !sourceRetirementComplete(r) {
		return errors.New("NETWORK_CAPTURE_SOURCE_RETIREMENT_IN_PROGRESS")
	}
	if r.LastRequestID != "" && r.SourceRetirement == nil {
		proof := r.Result.AdmissionProof
		if r.StopRequestID == "" || r.Result.Operation.RequestID != r.StopRequestID || r.Result.Operation.Kind != "stop" || r.Result.Operation.State != "completed" || proof == nil || proof.Generation != r.Plan.Owner.Generation || proof.PlanHash != r.Plan.PlanHash || proof.StopRequestID != r.StopRequestID || proof.Basis != "fenced_before_admission" && proof.Basis != "admitted_producers_drained" {
			return errors.New("HARMONY_CAPTURE_STOP_UNCONFIRMED")
		}
	}
	return nil
}

func (s *HarmonyCaptureService) admitRunSourceControllerReset(ctx context.Context, r harmonyCaptureRecord) error {
	if r.SourceRetirement.ControllerResetDispatched {
		return s.resumeUnclaimedSourceController(ctx, r)
	}
	admitted := false
	r, err := s.updateSource(ctx, r.WorkspaceID, r.Plan.Owner.CaptureID, r.SourceRetirement.RequestID, func(current *harmonyCaptureRecord) error {
		q := current.SourceRetirement
		if q.Hold == nil || (q.Proof == nil && (q.OSRetirement == nil || q.OSRetirement.ProofRef == "")) || q.ControllerResetDispatched || harmonySelectedControllerPlan(q) == nil {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_UNCONFIRMED")
		}
		for _, carrier := range q.ControlCarriers {
			if carrier.State != "closed" || carrier.ReceiptRef == "" {
				return errors.New("HARMONY_SOURCE_CARRIER_CLOSURE_UNCONFIRMED")
			}
		}
		var preparation contracts.PreparationRecord
		if _, err := s.n.DB.GetInWorkspace(ctx, "preparation", q.Input.PreparationID, current.WorkspaceID, &preparation); err != nil {
			return err
		}
		if preparation.State != "resources_closed" {
			return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
		}
		for _, resource := range preparation.Resources {
			if resource.OwnerID != preparation.PreparationID || resource.DeviceID != current.Device.DeviceID || resource.Status != "closed" || resource.ProofRef == "" {
				return errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
			}
		}
		q.ControllerResetDispatched = true
		admitted = true
		return nil
	})
	if err != nil {
		return err
	}
	return &RunCaptureSourceControllerRequired{Device: r.SourceRetirement.Controller, Preparation: *harmonySelectedControllerPlan(r.SourceRetirement), ResetAdmitted: admitted}
}

func (s *HarmonyCaptureService) resumeUnclaimedSourceController(ctx context.Context, r harmonyCaptureRecord) error {
	q := r.SourceRetirement
	plan := harmonySelectedControllerPlan(q)
	if q.Hold == nil || plan == nil || q.Proof == nil && (q.OSRetirement == nil || q.OSRetirement.ProofRef == "") {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_UNCONFIRMED")
	}
	var current contracts.Device
	if _, err := s.n.DB.Get(ctx, "device", r.Device.DeviceID, &current); err != nil {
		return err
	}
	birth := q.Controller
	if current.DeviceID != birth.DeviceID || current.PreparationID != birth.PreparationID || current.SessionID != birth.SessionID || current.HoldID != birth.HoldID || current.Epoch != birth.Epoch || current.ConnectionGeneration != birth.ConnectionGeneration || current.BootIdentity != birth.BootIdentity || current.PlatformIdentityRef != birth.PlatformIdentityRef || current.Platform != birth.Platform || current.Kind != birth.Kind || current.DebugTarget != birth.DebugTarget || current.ActiveInputID != "" || !current.Fenced {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	// Validate the original interrupted input as well. Only the device's lane
	// changed to empty after the independently proved source/session closure.
	if _, err := s.n.harmonyRunSourceGuards(ctx, r, birth); err != nil {
		return err
	}
	for _, carrier := range q.ControlCarriers {
		if carrier.State != "closed" || carrier.ReceiptRef == "" {
			return errors.New("HARMONY_SOURCE_CARRIER_CLOSURE_UNCONFIRMED")
		}
	}
	var original contracts.PreparationRecord
	if _, err := s.n.DB.GetInWorkspace(ctx, "preparation", q.Input.PreparationID, r.WorkspaceID, &original); err != nil {
		return err
	}
	if original.State != "resources_closed" {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
	}
	for _, resource := range original.Resources {
		if resource.OwnerID != original.PreparationID || resource.DeviceID != current.DeviceID || resource.Status != "closed" || resource.ProofRef == "" {
			return errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
		}
	}
	var session contracts.ResourceClosure
	id := "execution-session:" + current.DeviceID + ":" + current.SessionID
	if _, err := s.n.DB.GetInWorkspace(ctx, "closure", id, r.WorkspaceID, &session); err != nil {
		return err
	}
	if session.ResourceID != id || session.Kind != "native_session" || session.DeviceID != current.DeviceID || session.Status != "closed" || session.ProofRef != "native-session-source-closed:"+original.PreparationID+":"+current.SessionID {
		return errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
	}
	var preparation contracts.PreparationRecord
	if _, err := s.n.DB.Get(ctx, "preparation", plan.PreparationID, &preparation); !errors.Is(err, store.ErrNotFound) {
		if err != nil {
			return err
		}
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_UNCONFIRMED")
	}
	for _, resource := range plan.Resources {
		var existing contracts.ResourceClosure
		if _, err := s.n.DB.Get(ctx, "closure", resource.ResourceID, &existing); !errors.Is(err, store.ErrNotFound) {
			if err != nil {
				return err
			}
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_UNCONFIRMED")
		}
	}
	return &RunCaptureSourceControllerRequired{Device: current, Preparation: *plan, ResetAdmitted: true, ResumeOnly: true}
}

func (n *Netplane) harmonyRunRetirementControllerGuards(ctx context.Context, r harmonyCaptureRecord, current contracts.Device) ([]store.Doc, error) {
	q := r.SourceRetirement
	if q == nil || q.Hold == nil || !q.ControllerResetDispatched || (q.Proof == nil && (q.OSRetirement == nil || q.OSRetirement.ProofRef == "")) || harmonySelectedControllerPlan(q) == nil || current.PreparationID != harmonySelectedControllerPlan(q).PreparationID || current.PreparationID == q.Controller.PreparationID || current.SessionID == "" || current.SessionID == q.Controller.SessionID || current.ActiveInputID != "" || current.Fenced {
		return nil, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_UNCONFIRMED")
	}
	docs, err := n.harmonyRunSourceGuards(ctx, r, current)
	if err != nil {
		return nil, err
	}
	var original contracts.PreparationRecord
	or, err := n.DB.GetInWorkspace(ctx, "preparation", q.Input.PreparationID, r.WorkspaceID, &original)
	if err != nil {
		return nil, err
	}
	if original.State != "resources_closed" {
		return nil, errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
	}
	for _, resource := range original.Resources {
		if resource.OwnerID != original.PreparationID || resource.DeviceID != current.DeviceID || resource.Status != "closed" || resource.ProofRef == "" {
			return nil, errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
		}
	}
	var closed contracts.ResourceClosure
	id := "execution-session:" + current.DeviceID + ":" + q.Controller.SessionID
	cr, err := n.DB.GetInWorkspace(ctx, "closure", id, r.WorkspaceID, &closed)
	if err != nil {
		return nil, err
	}
	if closed.ResourceID != id || closed.Kind != "native_session" || closed.DeviceID != current.DeviceID || closed.Status != "closed" || closed.ProofRef != "native-session-source-closed:"+original.PreparationID+":"+q.Controller.SessionID {
		return nil, errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
	}
	var preparation contracts.PreparationRecord
	pr, err := n.DB.GetInWorkspace(ctx, "preparation", current.PreparationID, r.WorkspaceID, &preparation)
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"artifact", "testArtifact", "artifactHash", "testArtifactHash", "captureSourceControllerHash"} {
		if providers.Parameter(preparation, key) != providers.Parameter(*harmonySelectedControllerPlan(q), key) {
			return nil, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_CHANGED")
		}
	}
	if captureHash(preparation.Parameters["productEntries"]) != captureHash(harmonySelectedControllerPlan(q).Parameters["productEntries"]) {
		return nil, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_CHANGED")
	}
	base, birth := preparation.BaseDevice, q.Controller
	// Claim records the new preparation ID in BaseDevice; its retained original
	// session/hold/boot and the old source's closure establish this handoff.
	if preparation.Kind != "executor" || preparation.State != "completed" || preparation.WorkspaceID != r.WorkspaceID || preparation.DeviceID != current.DeviceID || base.PreparationID != preparation.PreparationID || base.SessionID != birth.SessionID || base.HoldID != birth.HoldID || base.Epoch != birth.Epoch || base.BootIdentity != birth.BootIdentity || base.PlatformIdentityRef != birth.PlatformIdentityRef || base.Platform != birth.Platform || base.Kind != birth.Kind || base.ActiveInputID != "" || !base.Fenced || preparation.CandidateDevice.PreparationID != current.PreparationID || preparation.CandidateDevice.SessionID != current.SessionID || preparation.CandidateDevice.ConnectionGeneration != current.ConnectionGeneration || preparation.CandidateDevice.HoldID != current.HoldID || preparation.CandidateDevice.BootIdentity != current.BootIdentity || providers.BindingString(preparation, "configurationPreparationId") != current.PreparationID || providers.BindingString(preparation, "sessionId") != current.SessionID || providers.BindingString(preparation, "connectionGeneration") != current.ConnectionGeneration || current.PlatformIdentityRef != birth.PlatformIdentityRef {
		return nil, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	if phase := q.OSRetirement; phase != nil {
		// The original receipt binds its historical source boot. This completed
		// preparation binds the current controller's independently measured boot.
		if !phase.Admitted || phase.ProofRef == "" || current.BootIdentity == "" || providers.BindingString(preparation, "bootIdentity") != current.BootIdentity || providers.BindingString(preparation, "bootIdentitySource") == "" || providers.BindingString(preparation, "bootIdentityError") != "" {
			return nil, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		if phase.FenceController != nil && !sameHarmonyRetirementController(*phase.FenceController, current) {
			return nil, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		if q.RetirementController != nil && !sameHarmonyRetirementController(*q.RetirementController, current) {
			return nil, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		for _, resource := range original.Resources {
			if resource.ResourceID == q.SourceResourceID && resource.ProofRef != phase.ProofRef {
				return nil, errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_CHANGED")
			}
		}
		for _, carrier := range q.ControlCarriers {
			if carrier.State != "closed" || carrier.ReceiptRef == "" {
				return nil, errors.New("HARMONY_SOURCE_CARRIER_CLOSURE_UNCONFIRMED")
			}
		}
	} else if current.BootIdentity != birth.BootIdentity {
		return nil, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	return append(docs, store.Doc{Kind: "preparation", ID: original.PreparationID, Workspace: r.WorkspaceID, Expected: &or, ReadOnly: true}, store.Doc{Kind: "preparation", ID: preparation.PreparationID, Workspace: r.WorkspaceID, Expected: &pr, ReadOnly: true}, store.Doc{Kind: "closure", ID: id, Workspace: r.WorkspaceID, Expected: &cr, ReadOnly: true}), nil
}

// Called only while the Orchestrator owns the run/device finalization gate.
func (n *Netplane) CloseRunCaptureSource(ctx context.Context, p authz.Principal, workspace, sessionID, requestID string, input contracts.NetworkCaptureSourceTerminationRequest, hold contracts.Hold, controllerPlan *contracts.PreparationRecord) error {
	if err := p.Require("network.manual", workspace, true); err != nil {
		return err
	}
	var session Session
	if _, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session); err != nil {
		return err
	}
	if isIOSPacketCapture(session) {
		if controllerPlan != nil {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_SCOPE_INVALID")
		}
		return n.closeIOSPacketSessionSource(ctx, p, session, requestID, input, hold)
	}
	if session.Capture.Facts.Platform == "harmony" {
		if sessionPrincipal(session) != p.ID || session.Owner.Kind != "run" || session.Owner.RunID != hold.OwnerID || session.DeviceID != hold.DeviceID || hold.OwnerKind != "run" || hold.WorkspaceID != workspace || hold.HoldID == "" || requestID == "" {
			return errors.New("NETWORK_SESSION_OWNER_CHANGED")
		}
		return n.closeHarmonySessionSource(ctx, p, session, requestID, input, hold, controllerPlan)
	}
	if input.ControllerArtifact != "" || input.ControllerTestArtifact != "" || controllerPlan != nil {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_SCOPE_INVALID")
	}
	if err := n.closeAndroidSessionSource(ctx, p, workspace, sessionID, requestID, input, hold); err != nil {
		return err
	}
	_, err := n.CloseRun(ctx, workspace, sessionID, hold.DeviceID, hold.OwnerID)
	return err
}

func sameAndroidSourceHold(expected, actual contracts.Hold) bool {
	if expected.HoldID == "" {
		return actual.HoldID == ""
	}
	return expected.HoldID == actual.HoldID && expected.DeviceID == actual.DeviceID && expected.WorkspaceID == actual.WorkspaceID && expected.OwnerKind == "run" && actual.OwnerKind == expected.OwnerKind && expected.OwnerID == actual.OwnerID && expected.Epoch == actual.Epoch && expected.SessionID == actual.SessionID && (actual.State == "active" || actual.State == "needs_attention")
}

func androidSourceAuthorization(r androidCaptureRecord) providers.SourceRetirementAuthorization {
	q := r.SourceRetirement
	return providers.SourceRetirementAuthorization{WorkspaceID: r.Capture.WorkspaceID, SessionID: r.Capture.SessionID, CaptureID: r.Capture.CaptureID, Generation: r.Plan.Owner.Generation, PlanHash: r.Plan.PlanHash, StopRequestID: r.Capture.StopIntent.RequestID, RequestID: q.RequestID, PreparationID: q.Input.PreparationID, ConnectionGeneration: q.Input.ConnectionGeneration, SourceResourceID: q.SourceResourceID, HoldID: q.Hold.HoldID, RunID: q.Hold.OwnerID}
}

func (n *Netplane) authorizeAndroidSourceClose(r androidCaptureRecord, prep contracts.PreparationRecord, device contracts.Device, authorization providers.SourceRetirementAuthorization) error {
	q := r.SourceRetirement
	if q == nil || captureHash(androidSourceAuthorization(r)) != captureHash(authorization) || providers.BindingString(prep, "configurationPreparationId") != q.Input.PreparationID || prep.DeviceID != device.DeviceID || device.PreparationID != q.Controller.PreparationID || device.ConnectionGeneration != q.Input.ConnectionGeneration || device.PlatformIdentityRef != q.Controller.PlatformIdentityRef || device.BootIdentity != q.Controller.BootIdentity || device.HoldID != q.Hold.HoldID || device.ActiveInputID != "" || !device.Fenced {
		return errors.New("NETWORK_CAPTURE_SOURCE_AUTHORITY_REQUIRED")
	}
	if prep.Kind == "wireless" {
		return nil // The source record is closed by the existing dependency chain.
	}
	for _, resource := range prep.Resources {
		if resource.ResourceID == q.SourceResourceID && resource.Kind == "android_native_process" && resource.OwnerScope == "studio" && resource.OwnerID == prep.PreparationID && resource.DeviceID == device.DeviceID {
			// Once dispatch was admitted, missing acknowledgement is unknown forever;
			// do not even query the package ContentProvider and accidentally relaunch it.
			if q.TerminationDispatched && resource.Metadata["sourceTerminationAcknowledgementRef"] == nil && q.ProofRef == "" {
				return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
			}
			return nil
		}
	}
	return errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
}

// Run attempts own independent native admissions. The reusable Session capture
// summary remains the manual source and must never select a run's retirement.
// Caller holds n.mu; the finalization gate prevents new run admissions.
func (n *Netplane) androidRunSourceRecordLocked(ctx context.Context, session Session, input contracts.NetworkCaptureSourceTerminationRequest, hold contracts.Hold) (androidCaptureRecord, error) {
	var run contracts.Run
	if _, err := n.DB.GetInWorkspace(ctx, "run", hold.OwnerID, session.WorkspaceID, &run); err != nil {
		return androidCaptureRecord{}, err
	}
	if run.RunID != session.Owner.RunID || run.SealedAt == "" || run.DefinitionHash != session.Owner.DefinitionHash || run.NetworkSessions[session.DeviceID] != session.SessionID {
		return androidCaptureRecord{}, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	var selected androidCaptureRecord
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := n.DB.GetInWorkspace(ctx, "attempt", id, session.WorkspaceID, &attempt); err != nil {
			return selected, err
		}
		if attempt.AttemptID != id || attempt.RunID != run.RunID {
			return selected, errors.New("ANDROID_CAPTURE_ATTEMPT_OWNER_CHANGED")
		}
		if attempt.DeviceID != session.DeviceID {
			continue
		}
		var index androidAttemptCapture
		_, err := n.DB.GetInWorkspace(ctx, "android_attempt_capture", id, session.WorkspaceID, &index)
		if errors.Is(err, store.ErrNotFound) {
			// The index and native Prepare intent are one atomic admission.
			continue
		}
		if err != nil {
			return selected, err
		}
		r, err := n.AndroidCapture.attemptRecord(ctx, session.WorkspaceID, run.RunID, id, index.Ownership.BindingID)
		if err != nil {
			return selected, err
		}
		if r.Capture.CaptureID != index.CaptureID || r.Capture.SessionID != session.SessionID || r.Capture.PrincipalID != sessionPrincipal(session) || r.Device.DeviceID != session.DeviceID || r.Ownership.Client.ClientGeneration != hold.HoldID || r.Ownership.Client.DefinitionHash != run.DefinitionHash || attempt.DefinitionHash != run.DefinitionHash || attempt.BindingID != "" && attempt.BindingID != r.Capture.BindingID {
			return selected, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
		}
		if _, err := n.AndroidCapture.attemptGuardsLocked(ctx, r, true); err != nil {
			return selected, err
		}
		if r.Capture.State == "closed" {
			if err := n.AndroidCapture.attemptClosedProof(ctx, r); err != nil {
				return selected, err
			}
			if r.SourceRetirement == nil || r.SourceRetirement.Input != input {
				continue
			}
			if !androidSourceRetirementComplete(r) || !sameAndroidSourceHold(r.SourceRetirement.Hold, hold) {
				return selected, errors.New("NETWORK_CAPTURE_SOURCE_INTENT_CHANGED")
			}
			var prep contracts.PreparationRecord
			if _, err := n.DB.Get(ctx, "preparation", input.PreparationID, &prep); err != nil {
				return selected, err
			}
			if prep.State == "resources_closed" {
				continue
			}
		} else {
			if input.PreparationID != r.Capture.Owner.PreparationID {
				return selected, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
			}
			if _, err := n.AndroidCapture.operationGuardsLocked(ctx, r, true); err != nil {
				return selected, err
			}
		}
		if selected.Capture.CaptureID != "" {
			return selected, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
		}
		selected = r
	}
	return selected, nil
}

func (n *Netplane) androidSourceIntentGuardsLocked(ctx context.Context, r androidCaptureRecord) ([]store.Doc, error) {
	guards, err := n.AndroidCapture.operationGuardsLocked(ctx, r, true)
	if err != nil || r.Ownership.Kind != "attempt" {
		return guards, err
	}
	var index androidAttemptCapture
	revision, err := n.DB.GetInWorkspace(ctx, "android_attempt_capture", r.Ownership.AttemptID, r.Capture.WorkspaceID, &index)
	if err != nil {
		return nil, err
	}
	if index.CaptureID != r.Capture.CaptureID || index.Ownership != r.Ownership {
		return nil, errors.New("ANDROID_CAPTURE_ATTEMPT_OWNER_CHANGED")
	}
	return append(guards, store.Doc{Kind: "android_attempt_capture", ID: r.Ownership.AttemptID, Workspace: r.Capture.WorkspaceID, Expected: &revision, ReadOnly: true}), nil
}

func (n *Netplane) closeAndroidSessionSource(ctx context.Context, p authz.Principal, workspace, sessionID, requestID string, input contracts.NetworkCaptureSourceTerminationRequest, hold contracts.Hold) error {
	if err := p.Require("network.manual", workspace, true); err != nil {
		return err
	}
	if n.AndroidCapture == nil || n.FenceCaptureSource == nil || n.CloseCaptureSource == nil || requestID == "" {
		return errors.New("NETWORK_CAPTURE_SOURCE_UNSUPPORTED")
	}
	n.mu.Lock()
	var session Session
	_, err := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
	if err == nil && (sessionPrincipal(session) != p.ID || session.Capture.Facts.Platform != "android" || (hold.HoldID == "" && session.Capture.Facts.NativeCaptureID == "") || (hold.HoldID == "" && session.Owner.Kind != "manual") || (hold.HoldID != "" && (session.Owner.Kind != "run" || session.Owner.RunID != hold.OwnerID || session.DeviceID != hold.DeviceID || hold.WorkspaceID != workspace || hold.OwnerKind != "run"))) {
		err = errors.New("NETWORK_SESSION_OWNER_CHANGED")
	}
	var r androidCaptureRecord
	if err == nil {
		if hold.HoldID == "" {
			r, _, err = n.AndroidCapture.record(ctx, workspace, session.Capture.Facts.NativeCaptureID)
		} else {
			r, err = n.androidRunSourceRecordLocked(ctx, session, input, hold)
		}
	}
	n.mu.Unlock()
	if err != nil || r.Capture.CaptureID == "" {
		return err
	}
	selectedCaptureID := r.Capture.CaptureID
	if input.PreparationID != r.Capture.Owner.PreparationID {
		return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	if r.Capture.State == "closed" && r.SourceRetirement == nil {
		return n.AndroidCapture.attemptClosedProof(ctx, r)
	}
	var prep contracts.PreparationRecord
	pr, err := n.DB.Get(ctx, "preparation", input.PreparationID, &prep)
	if err != nil {
		return err
	}
	if err = p.Require("network.manual", prep.WorkspaceID, true); err != nil {
		return err
	}
	if r.SourceRetirement == nil {
		// Preserve any finite prefix that the existing read path can actually
		// import. Only its durable native uncertainty may yield to independent OS
		// termination; storage/owner errors remain fatal.
		if _, readErr := n.AndroidCapture.status(ctx, workspace, r.Capture.CaptureID, r.LastRequestID); readErr != nil {
			var uncertainty *androidCaptureUncertainty
			if !errors.As(readErr, &uncertainty) {
				return readErr
			}
		}
		current, currentErr := n.captureControlDevice(ctx, r.Device)
		if currentErr != nil {
			return currentErr
		}
		if current.ConnectionGeneration != input.ConnectionGeneration {
			return errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
		}
		if _, err := n.captureNativeOwnerGuards(ctx, workspace, current, r.Plan.Owner); err != nil {
			return err
		}
		current, err = n.FenceCaptureSource(ctx, workspace, r.Device.DeviceID, current.PreparationID, input.ConnectionGeneration, hold)
		if err != nil {
			return err
		}
		n.mu.Lock()
		r, rev, loadErr := n.AndroidCapture.record(ctx, workspace, r.Capture.CaptureID)
		sr, sessionErr := n.DB.GetInWorkspace(ctx, "network_session", sessionID, workspace, &session)
		var fenced contracts.Device
		_, deviceErr := n.DB.Get(ctx, "device", current.DeviceID, &fenced)
		err = errors.Join(loadErr, sessionErr, deviceErr)
		if err == nil && captureHash(fenced) != captureHash(current) {
			err = store.ErrConflict
		}
		if err == nil && (sessionPrincipal(session) != p.ID || r.Capture.SessionID != sessionID || r.Capture.Owner.PreparationID != input.PreparationID || r.Device.PreparationID != current.PreparationID || current.ConnectionGeneration != input.ConnectionGeneration || r.Device.PlatformIdentityRef != current.PlatformIdentityRef || r.Device.BootIdentity == "" || r.Device.BootIdentity != current.BootIdentity || r.Capture.State == "closed" || r.SourceRetirement != nil || r.Ownership.Kind == "attempt" && (r.Ownership.RunID != hold.OwnerID || r.Ownership.Client.ClientGeneration != hold.HoldID || r.Ownership.Client.DefinitionHash != session.Owner.DefinitionHash)) {
			err = errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
		}
		source := ""
		if err == nil {
			for _, v := range prep.Resources {
				if v.Kind == "android_native_process" && v.OwnerScope == "studio" && v.OwnerID == prep.PreparationID && v.DeviceID == current.DeviceID &&
					(v.Status != "closed" || v.ProofRef != "") {
					if source != "" {
						err = errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
					}
					source = v.ResourceID
				}
			}
			if source == "" {
				err = errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
			}
		}
		var guards []store.Doc
		if err == nil {
			guards, err = n.androidSourceIntentGuardsLocked(ctx, r)
		}
		if err == nil {
			r.SourceRetirement = &androidSourceRetirement{RequestID: requestID, Input: input, Controller: current, SourceResourceID: source, Hold: hold}
			session.State = "unresolved"
			for i := range guards {
				if guards[i].Kind == "network_session" && guards[i].ID == sessionID {
					guards[i] = store.Doc{Kind: "network_session", ID: sessionID, Workspace: workspace, Expected: &sr, Value: session}
				}
			}
			guards = append(guards, store.DeviceBindingGuard(current), store.Doc{Kind: "preparation", ID: prep.PreparationID, Workspace: prep.WorkspaceID, Expected: &pr, ReadOnly: true}, store.Doc{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: workspace, Expected: &rev, Value: r})
			err = n.DB.Batch(ctx, guards, "network.android_capture_source_intent", r.Capture.BindingID, map[string]any{"captureId": r.Capture.CaptureID, "sourceRequestId": requestID})
			if err == nil && n.listeners[sessionID] != nil {
				n.listeners[sessionID].session = session
			}
		}
		n.mu.Unlock()
		if err != nil {
			return err
		}
	}
	r, _, err = n.AndroidCapture.record(ctx, workspace, selectedCaptureID)
	if err != nil {
		return err
	}
	if r.SourceRetirement == nil || r.SourceRetirement.Input != input || !sameAndroidSourceHold(r.SourceRetirement.Hold, hold) {
		return errors.New("NETWORK_CAPTURE_SOURCE_INTENT_CHANGED")
	}
	if androidSourceRetirementComplete(r) && prep.State == "resources_closed" {
		return nil
	}
	if err = n.closeAndroidCaptureObservers(ctx, workspace, r.Capture.CaptureID); err != nil {
		return err
	}
	_, err = n.CloseCaptureSource(ctx, prep.WorkspaceID, r.SourceRetirement.Controller.PreparationID, androidSourceAuthorization(r))
	return err
}

func (n *Netplane) admitAndroidSourceTermination(ctx context.Context, prep contracts.PreparationRecord, resource contracts.ResourceClosure, authorization providers.SourceRetirementAuthorization) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	r, rev, err := n.AndroidCapture.record(ctx, authorization.WorkspaceID, authorization.CaptureID)
	if err != nil {
		return err
	}
	var current contracts.Device
	_, err = n.DB.Get(ctx, "device", r.Device.DeviceID, &current)
	if err != nil {
		return err
	}
	if err = n.authorizeAndroidSourceClose(r, prep, current, authorization); err != nil {
		return err
	}
	if resource.ResourceID != r.SourceRetirement.SourceResourceID || r.SourceRetirement.TerminationDispatched {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
	}
	var selected contracts.PreparationRecord
	_, err = n.DB.GetInWorkspace(ctx, "preparation", prep.PreparationID, prep.WorkspaceID, &selected)
	if err != nil {
		return err
	}
	if captureHash(selected) != captureHash(prep) {
		return store.ErrConflict
	}
	docs, err := n.captureNativeOwnerGuards(ctx, r.Capture.WorkspaceID, current, r.Plan.Owner)
	if err != nil {
		return err
	}
	docs = append(docs, store.DeviceBindingGuard(current))
	// The selected source is the exact record passed by Authority; its revision
	// is also retained by the source guard above.
	if q := r.SourceRetirement; q.Hold.HoldID != "" {
		var hold contracts.Hold
		hr, readErr := n.DB.GetInWorkspace(ctx, "hold", q.Hold.HoldID, authorization.WorkspaceID, &hold)
		if readErr != nil {
			return readErr
		}
		if !sameAndroidSourceHold(q.Hold, hold) {
			return errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
		}
		docs = append(docs, store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: authorization.WorkspaceID, Expected: &hr, ReadOnly: true})
	}
	r.SourceRetirement.TerminationDispatched = true
	docs = append(docs, store.Doc{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: authorization.WorkspaceID, Expected: &rev, Value: r})
	return n.DB.Batch(ctx, docs, "network.android_capture_source_dispatched", r.Capture.BindingID, map[string]any{"sourceRequestId": authorization.RequestID})
}

func (n *Netplane) commitAndroidSourceTermination(ctx context.Context, prep contracts.PreparationRecord, source contracts.ResourceClosure, authorization providers.SourceRetirementAuthorization) error {
	if source.Kind != "android_native_process" || source.Status != "closed" || source.ProofRef == "" || source.ResourceID != authorization.SourceResourceID || source.OwnerID != prep.PreparationID || source.DeviceID != prep.DeviceID {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_UNCONFIRMED")
	}
	raw, _, release, err := n.Evidence.ReadOwned(ctx, source.ProofRef, authorization.WorkspaceID)
	if err != nil {
		return err
	}
	defer release()
	var proof providers.SourceTerminationReceipt
	if contracts.DecodeJSON(raw, &proof) != nil || proof.Android == nil || !proof.ProcessExited || proof.PlatformState != "disconnected" || proof.PreparationID != prep.PreparationID || proof.SourceResourceID != source.ResourceID || proof.DeviceID != prep.DeviceID || proof.Android.NetworkSessionID != authorization.SessionID || !proof.Android.VPNDisconnected || !proof.Android.NetworkAbsent || !proof.Android.InterfaceAbsent {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	r, rev, err := n.AndroidCapture.record(ctx, authorization.WorkspaceID, authorization.CaptureID)
	if err != nil {
		return err
	}
	if r.SourceRetirement == nil || captureHash(androidSourceAuthorization(r)) != captureHash(authorization) || proof.BootIdentity != r.Device.BootIdentity || proof.PlatformIdentityRef != r.Device.PlatformIdentityRef {
		return errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
	}
	facts := proof.Android
	if facts.KernelTUNAbsent || !facts.UIDProcessesAbsent {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
	}
	provider, ok := n.AndroidCapture.config.Adapter.(providers.NetworkCaptureSourceProvider)
	if !ok {
		return errors.New("ANDROID_CAPTURE_SOURCE_PROOF_UNAVAILABLE")
	}
	identity, err := provider.NetworkCaptureSourceIdentity(prep)
	if err != nil || identity.PreparationID != proof.PreparationID || identity.DeviceID != proof.DeviceID || identity.Hardware != proof.PlatformIdentityRef || identity.Boot != proof.BootIdentity || identity.UserID != facts.UserID || identity.UID != facts.UID || identity.PID != facts.PID || identity.StartTicks != facts.ProcessStartTicks || identity.ArtifactHash != facts.ArtifactHash || identity.SignerHash != facts.SignerSHA256 {
		return errors.Join(errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID"), err)
	}
	switch facts.Basis {
	case "force_stopped":
		if !r.SourceRetirement.TerminationDispatched || !facts.StopAcknowledged {
			return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
		}
		switch facts.VPNStateAtStop {
		case "active_owned":
			if facts.InterfaceRetirementBasis != "observed_owned_interface_absent" || facts.VPNNetworkID == "" || facts.VPNInterface == "" {
				return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
			}
		case "inactive_owned_process":
			if facts.InterfaceRetirementBasis != "owned_process_fd_release" || facts.VPNNetworkID != "" || facts.VPNInterface != "" {
				return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
			}
		default:
			return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
		}
	case "already_exited":
		if r.SourceRetirement.TerminationDispatched || facts.StopAcknowledged || facts.VPNStateAtStop != "" || facts.InterfaceRetirementBasis != "owned_process_fd_release" || facts.VPNNetworkID != "" || facts.VPNInterface != "" {
			return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
		}
	default:
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
	}
	var observations map[string]string
	if contracts.DecodeJSON([]byte(proof.PlatformOutput), &observations) != nil || len(observations) == 0 || len(observations) != len(facts.InventoryHashes) || proof.ProcessInventory != observations["processesAfter"] {
		return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
	}
	for key, value := range observations {
		if facts.InventoryHashes[key] != digest.Hash([]byte(value)) {
			return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
		}
	}
	if facts.InterfaceRetirementBasis == "owned_process_fd_release" {
		for _, key := range []string{"originalProcess", "processesBefore", "processesAfter", "vpnBefore", "vpnAfter", "connectivityBefore", "connectivityAfter", "ownedNetworkFrontierBefore", "ownedNetworkFrontierAfter"} {
			if observations[key] == "" {
				return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
			}
		}
		if observations["ownedNetworkFrontierBefore"] != observations["ownedNetworkFrontierAfter"] {
			return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
		}
		if facts.Basis == "already_exited" {
			for _, key := range []string{"originalOwner", "launcherTerminal", "sourceBoot", "observedBoot"} {
				if observations[key] == "" {
					return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
				}
			}
		} else {
			for _, key := range []string{"processesBeforeStop", "vpnBeforeStop", "connectivityBeforeStop", "ownedNetworkFrontierBeforeStop"} {
				if observations[key] == "" {
					return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
				}
			}
		}
	}
	if androidSourceRetirementComplete(r) {
		if r.Capture.ProofRef != source.ProofRef {
			return errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_CHANGED")
		}
		return nil
	}
	var owner androidCaptureOwner
	or, err := n.DB.Get(ctx, "android_capture_owner", r.Device.DeviceID, &owner)
	if err != nil {
		return err
	}
	if owner.CaptureID != r.Capture.CaptureID || owner.WorkspaceID != r.Capture.WorkspaceID {
		return errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED")
	}
	var closure contracts.ResourceClosure
	cr, err := n.DB.GetInWorkspace(ctx, "closure", r.Capture.ResourceID, r.Capture.WorkspaceID, &closure)
	if err != nil {
		return err
	}
	want := captureResource(r)
	if closure.Kind != want.Kind || closure.OwnerScope != want.OwnerScope || closure.OwnerID != want.OwnerID || closure.DeviceID != want.DeviceID || captureHash(closure.Metadata) != captureHash(want.Metadata) || closure.Status == "closed" {
		return errors.New("ANDROID_CAPTURE_CLOSURE_OWNER_CHANGED")
	}
	docs, err := n.retireCaptureRootDocs(ctx, r.Capture.WorkspaceID, r.Capture.CaptureID, r.Plan.Owner.Generation)
	if err != nil {
		return err
	}
	r.SourceRetirement.ProofRef, r.SourceRetirement.ProofBasis = source.ProofRef, facts.Basis
	r.Capture.State, r.Capture.ProofRef, r.Capture.UpdatedAt, r.Pending = "closed", source.ProofRef, store.Now(), false
	closure.Status, closure.ProofRef, closure.Reason = "closed", source.ProofRef, "independent owned Android process/VPN/interface retirement; native Stop and journal unchanged"
	owner.CaptureID, owner.WorkspaceID = "", ""
	gap := captureGap(r, "native_journal_unavailable_after_source_retirement")
	gap["sourceTerminationProofRef"] = source.ProofRef
	docs = append(docs, store.Doc{Kind: "android_capture", ID: r.Capture.CaptureID, Workspace: r.Capture.WorkspaceID, Expected: &rev, Value: r}, store.Doc{Kind: "closure", ID: closure.ResourceID, Workspace: r.Capture.WorkspaceID, Expected: &cr, Value: closure}, store.Doc{Kind: "android_capture_owner", ID: owner.DeviceID, Expected: &or, Value: owner})
	return n.DB.Batch(ctx, docs, "network.capture_gap", r.Capture.BindingID, gap)
}

// This explicit package-reset owner fences only the current host capture. It
// neither contacts an orphan native journal nor reconstructs its deleted owner.
func validateHarmonyExecutorCapture(r harmonyCaptureRecord, prep contracts.PreparationRecord, device contracts.Device, scope providers.ExecutorReplacementScope) error {
	if scope.Harmony == nil || scope.PackageID != "dev.vilox.mobile" || scope.PreparationID != prep.PreparationID || scope.Device.DeviceID != device.DeviceID || scope.Hardware != device.PlatformIdentityRef ||
		device.Platform != "harmony" || !device.Fenced || device.HoldID != "" || device.ActiveInputID != "" || device.PreparationID != prep.PreparationID || device.SessionID != scope.Device.SessionID || device.ConnectionGeneration != scope.Device.ConnectionGeneration ||
		r.WorkspaceID != prep.WorkspaceID || r.Device.DeviceID != device.DeviceID || r.Device.PlatformIdentityRef != device.PlatformIdentityRef || r.Device.PreparationID != device.PreparationID || r.RunID != "" || r.AttemptID != "" || r.Plan.Owner.PreparationID != providers.BindingString(prep, "configurationPreparationId") {
		return errors.New("HARMONY_CAPTURE_EXECUTOR_OWNER_CHANGED")
	}
	return nil
}
func (n *Netplane) beforeHarmonyExecutorRetirement(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device, scope providers.ExecutorReplacementScope) error {
	n.mu.Lock()
	var replacement captureExecutorReplacement
	rr, err := n.DB.GetInWorkspace(ctx, "executor_replacement", scope.ReplacementID, prep.WorkspaceID, &replacement)
	if err == nil && (replacement.Public.State != "closing" || replacement.Public.Stage != "host" || captureHash(replacement.Scope) != captureHash(scope)) {
		err = errors.New("EXECUTOR_REPLACEMENT_OWNER_CHANGED")
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	var owner harmonyCaptureOwner
	or := int64(0)
	if err == nil {
		or, err = n.DB.Get(ctx, "harmony_capture_owner", device.DeviceID, &owner)
	}
	if errors.Is(err, store.ErrNotFound) || err == nil && owner.CaptureID == "" {
		n.mu.Unlock()
		return nil
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	if n.HarmonyCapture == nil {
		n.mu.Unlock()
		return errors.New("HARMONY_CAPTURE_CLEANUP_REQUIRED")
	}
	r, cr, err := n.HarmonyCapture.record(ctx, owner.WorkspaceID, owner.CaptureID)
	if err == nil {
		err = validateHarmonyExecutorCapture(r, prep, device, scope)
	}
	var session Session
	sr := int64(0)
	if err == nil {
		sr, err = n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Owner.NetworkSessionID, prep.WorkspaceID, &session)
	}
	if err == nil && (owner.DeviceID != device.DeviceID || owner.WorkspaceID != prep.WorkspaceID || replacement.Public.PrincipalID != r.PrincipalID || session.Owner.Kind != "manual" || session.Owner.RunID != "" || sessionPrincipal(session) != r.PrincipalID || session.Capture.Facts.NativeCaptureID != owner.CaptureID || session.DeviceID != device.DeviceID) {
		err = errors.New("HARMONY_CAPTURE_EXECUTOR_OWNER_CHANGED")
	}
	var fact executorCaptureRetirement
	fr := int64(0)
	create := false
	if err == nil {
		fr, err = n.DB.GetInWorkspace(ctx, "capture_executor_retirement", scope.ReplacementID, prep.WorkspaceID, &fact)
		if errors.Is(err, store.ErrNotFound) {
			fact = executorCaptureRetirement{Scope: scope, CaptureID: owner.CaptureID}
			create = true
			err = nil
		} else if err == nil && (captureHash(fact.Scope) != captureHash(scope) || fact.CaptureID != owner.CaptureID) {
			err = errors.New("HARMONY_CAPTURE_EXECUTOR_OWNER_CHANGED")
		}
	}
	if err == nil {
		session.State = "unresolved"
		doc := store.Doc{Kind: "capture_executor_retirement", ID: scope.ReplacementID, Workspace: prep.WorkspaceID, Value: fact, Expected: &fr}
		if create {
			doc.Expected = nil
			doc.CreateOnly = true
		}
		docs := []store.Doc{doc, {Kind: "executor_replacement", ID: scope.ReplacementID, Workspace: prep.WorkspaceID, Expected: &rr, ReadOnly: true}, {Kind: "harmony_capture_owner", ID: device.DeviceID, Expected: &or, ReadOnly: true}, {Kind: "harmony_capture", ID: owner.CaptureID, Workspace: prep.WorkspaceID, Expected: &cr, ReadOnly: true}, {Kind: "network_session", ID: session.SessionID, Workspace: prep.WorkspaceID, Expected: &sr, Value: session}}
		err = n.DB.Batch(ctx, docs, "network.capture_executor_retirement_admitted", r.BindingID, map[string]any{"replacementId": scope.ReplacementID, "captureId": owner.CaptureID})
		if err == nil && n.listeners[session.SessionID] != nil {
			n.listeners[session.SessionID].session = session
		}
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	if r.CarrierID != "" {
		if _, err = n.retireCaptureCarrier(ctx, r.WorkspaceID, r.CarrierID, r.EngineInstance != n.HarmonyCapture.config.EngineInstance); err != nil {
			return err
		}
	}
	// Join HTTP readers/writers as well as packet carrier producers. This does
	// not publish native EOF or change the original capture result/cursor.
	return n.stopSessionHost(ctx, session.SessionID)
}
func (n *Netplane) afterHarmonyExecutorRetirement(ctx context.Context, prep contracts.PreparationRecord, device contracts.Device, scope providers.ExecutorReplacementScope, proof string) error {
	n.mu.Lock()
	var replacement captureExecutorReplacement
	rr, err := n.DB.GetInWorkspace(ctx, "executor_replacement", scope.ReplacementID, prep.WorkspaceID, &replacement)
	if err == nil && (replacement.Public.State != "retired" || replacement.Public.Stage != "resources" || replacement.Public.ProofRef != proof || proof == "" || captureHash(replacement.Scope) != captureHash(scope)) {
		err = errors.New("EXECUTOR_RETIREMENT_UNCONFIRMED")
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	var fact executorCaptureRetirement
	fr, err := n.DB.GetInWorkspace(ctx, "capture_executor_retirement", scope.ReplacementID, prep.WorkspaceID, &fact)
	if errors.Is(err, store.ErrNotFound) {
		var owner harmonyCaptureOwner
		_, err = n.DB.Get(ctx, "harmony_capture_owner", device.DeviceID, &owner)
		if errors.Is(err, store.ErrNotFound) || err == nil && owner.CaptureID == "" {
			n.mu.Unlock()
			return nil
		}
		if err == nil {
			err = errors.New("HARMONY_CAPTURE_EXECUTOR_OWNER_CHANGED")
		}
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	r, cr, err := n.HarmonyCapture.record(ctx, prep.WorkspaceID, fact.CaptureID)
	if err == nil {
		err = validateHarmonyExecutorCapture(r, prep, device, scope)
	}
	if err == nil && (captureHash(fact.Scope) != captureHash(scope) || fact.ProofRef != "" && fact.ProofRef != proof) {
		err = errors.New("HARMONY_CAPTURE_EXECUTOR_OWNER_CHANGED")
	}
	if err == nil && fact.ProofRef == "" {
		var owner harmonyCaptureOwner
		var resource contracts.ResourceClosure
		var session Session
		or, e := n.DB.Get(ctx, "harmony_capture_owner", device.DeviceID, &owner)
		err = e
		resourceID := harmonyCaptureResource(r).ResourceID
		vr := int64(0)
		sr := int64(0)
		if err == nil {
			vr, err = n.DB.GetInWorkspace(ctx, "closure", resourceID, prep.WorkspaceID, &resource)
		}
		if err == nil {
			sr, err = n.DB.GetInWorkspace(ctx, "network_session", r.Plan.Owner.NetworkSessionID, prep.WorkspaceID, &session)
		}
		expected := harmonyCaptureResource(r)
		if err == nil && (owner.DeviceID != device.DeviceID || owner.CaptureID != fact.CaptureID || owner.WorkspaceID != prep.WorkspaceID || resource.Kind != expected.Kind || resource.OwnerID != expected.OwnerID || resource.OwnerScope != expected.OwnerScope || resource.DeviceID != device.DeviceID || session.Owner.Kind != "manual" || sessionPrincipal(session) != replacement.Public.PrincipalID || session.Capture.Facts.NativeCaptureID != fact.CaptureID) {
			err = errors.New("HARMONY_CAPTURE_EXECUTOR_OWNER_CHANGED")
		}
		var docs []store.Doc
		if err == nil {
			docs, err = n.retireCaptureRootDocs(ctx, prep.WorkspaceID, fact.CaptureID, r.Plan.Owner.Generation)
		}
		if err == nil {
			r.Closed, r.ProofRef = true, proof
			resource.Status, resource.ProofRef, resource.Reason = "closed", proof, "explicit Agent package reset; native capture result and missing journal remain unchanged"
			owner.CaptureID, owner.WorkspaceID = "", ""
			fact.ProofRef = proof
			docs = append(docs, store.Doc{Kind: "executor_replacement", ID: scope.ReplacementID, Workspace: prep.WorkspaceID, Expected: &rr, ReadOnly: true}, store.Doc{Kind: "network_session", ID: session.SessionID, Workspace: prep.WorkspaceID, Expected: &sr, ReadOnly: true}, store.Doc{Kind: "harmony_capture", ID: fact.CaptureID, Workspace: prep.WorkspaceID, Expected: &cr, Value: r}, store.Doc{Kind: "harmony_capture_owner", ID: device.DeviceID, Expected: &or, Value: owner}, store.Doc{Kind: "closure", ID: resourceID, Workspace: prep.WorkspaceID, Expected: &vr, Value: resource}, store.Doc{Kind: "capture_executor_retirement", ID: scope.ReplacementID, Workspace: prep.WorkspaceID, Expected: &fr, Value: fact})
			data := harmonyCaptureEvent(r)
			data["captureSourceRetired"], data["proofRef"], data["replacementId"], data["reason"] = true, proof, scope.ReplacementID, "harmony_executor_retired_with_unconfirmed_capture"
			err = n.DB.Batch(ctx, docs, "network.capture_gap", r.BindingID, data)
		}
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	return n.CloseSession(ctx, prep.WorkspaceID, r.Plan.Owner.NetworkSessionID)
}
