package authority

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

const sourceAcknowledgementKey = "sourceTerminationAcknowledgementRef"
const sourceOSObservationKey = "sourceOSRetirementObservationRef"

type captureSourceControllerPlanKey struct{}

// Plan with the ordinary provider before retiring the old source. The source
// intent retains this exact plan; its snapshot steps later freeze these hashes.
func (a *Authority) PlanCaptureSourceController(ctx context.Context, workspace string, expected contracts.Device, artifact, testArtifact string) (contracts.PreparationRecord, error) {
	var zero contracts.PreparationRecord
	if expected.Platform != "harmony" || expected.HoldID == "" || artifact == "" || testArtifact == "" {
		return zero, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PRODUCTS_REQUIRED")
	}
	lock := a.lane(expected.DeviceID)
	lock.Lock()
	current, err := a.Device(ctx, expected.DeviceID)
	lock.Unlock()
	if err != nil {
		return zero, err
	}
	if !sameControlIdentity(expected, current) || expected.ConnectionGeneration != current.ConnectionGeneration || expected.BootIdentity != current.BootIdentity || expected.PlatformIdentityRef != current.PlatformIdentityRef {
		return zero, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	adapter := a.providers[current.Platform]
	if adapter == nil {
		return zero, errors.New("PROVIDER_UNAVAILABLE")
	}
	host := a.studioInstance
	if provider, ok := adapter.(interface{ StudioInstance() string }); ok {
		host = provider.StudioInstance()
	}
	record := contracts.PreparationRecord{PreparationID: store.ID("prepare"), WorkspaceID: workspace, DeviceID: current.DeviceID, Kind: "executor", State: "preparing", BaseDevice: current,
		Parameters: map[string]any{"captureSourceControllerHash": contracts.NativeSourceHashes["harmony"]}, Resources: []contracts.ResourceClosure{}, Steps: []contracts.PreparationStep{}, Dependencies: []string{}, StudioInstance: host, KeepFenced: true, CreatedAt: store.Now(), UpdatedAt: store.Now()}
	record, err = adapter.PlanPreparation(ctx, record, providers.Preparation{WorkspaceID: workspace, Artifact: artifact, TestArtifact: testArtifact})
	if err != nil {
		return zero, err
	}
	if _, err := replacementProducts(record); err != nil {
		return zero, err
	}
	providers.AddStep(&record, "native_session")
	if err := lifecycle.Validate(record); err != nil {
		return zero, err
	}
	return record, nil
}

// This is the existing reset with an admitted current product plan, not a new
// recovery effect. The caller owns the original run/device completion gate.
func (a *Authority) ResetCaptureSourceController(ctx context.Context, workspace string, expected contracts.Device, plan contracts.PreparationRecord) (contracts.Device, error) {
	if expected.Platform != "harmony" || plan.WorkspaceID != workspace || plan.DeviceID != expected.DeviceID || plan.Kind != "executor" || !plan.KeepFenced || providers.Parameter(plan, "captureSourceControllerHash") != contracts.NativeSourceHashes["harmony"] {
		return expected, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PLAN_CHANGED")
	}
	if _, err := replacementProducts(plan); err != nil {
		return expected, err
	}
	return a.ResetExecution(context.WithValue(ctx, captureSourceControllerPlanKey{}, &plan), workspace, expected)
}

// Resume only an admitted reset which closed the original session but never
// claimed its new preparation. No Stop/Drain or existing setup step is replayed.
func (a *Authority) ResumeCaptureSourceController(ctx context.Context, workspace string, expected contracts.Device, plan contracts.PreparationRecord) (contracts.Device, error) {
	if expected.Platform != "harmony" || expected.ActiveInputID != "" || !expected.Fenced || plan.WorkspaceID != workspace || plan.DeviceID != expected.DeviceID || plan.Kind != "executor" || !plan.KeepFenced || providers.Parameter(plan, "captureSourceControllerHash") != contracts.NativeSourceHashes["harmony"] {
		return expected, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_PLAN_CHANGED")
	}
	if err := lifecycle.Validate(plan); err != nil {
		return expected, err
	}
	if _, err := replacementProducts(plan); err != nil {
		return expected, err
	}
	lock := a.lane(expected.DeviceID)
	lock.Lock()
	current, err := a.Device(ctx, expected.DeviceID)
	if err == nil && (!sameControlIdentity(expected, current) || expected.ConnectionGeneration != current.ConnectionGeneration || expected.BootIdentity != current.BootIdentity || expected.Epoch != current.Epoch || expected.Kind != current.Kind) {
		err = errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	if err == nil {
		var original contracts.PreparationRecord
		var closed bool
		original, closed, err = a.closedExecutorSource(ctx, current)
		if err == nil && !closed {
			err = errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
		}
		if err == nil {
			var session contracts.ResourceClosure
			_, err = a.Store.GetInWorkspace(ctx, "closure", sessionResourceID(current.DeviceID, current.SessionID), workspace, &session)
			if err == nil && (!nativeSessionClosed(session, current.DeviceID, current.SessionID) || session.ProofRef != "native-session-source-closed:"+original.PreparationID+":"+current.SessionID) {
				err = errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
			}
		}
	}
	if err == nil {
		var claimed contracts.PreparationRecord
		_, err = a.Store.Get(ctx, "preparation", plan.PreparationID, &claimed)
		if errors.Is(err, store.ErrNotFound) {
			err = nil
		} else if err == nil {
			err = errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_UNCONFIRMED")
		}
	}
	if err == nil {
		for _, resource := range plan.Resources {
			var existing contracts.ResourceClosure
			_, found := a.Store.Get(ctx, "closure", resource.ResourceID, &existing)
			if errors.Is(found, store.ErrNotFound) {
				continue
			}
			if found == nil {
				found = errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_UNCONFIRMED")
			}
			err = found
			break
		}
	}
	lock.Unlock()
	if err != nil {
		return expected, err
	}
	// Initial claim and all closure rows are CreateOnly in one transaction.
	// A competing/lost successful claim therefore cannot redispatch setup.
	return a.ResumeExecution(context.WithValue(ctx, captureSourceControllerPlanKey{}, &plan), workspace, current)
}

// Source termination reserves the same device lane used by Hold acquisition.
// No native IO occurs here; a later failure leaves an explicit cleanup fence,
// never a window in which an input can race the shared Mobile source stop.
func (a *Authority) FencePreparationCaptureSource(ctx context.Context, workspace, device, preparation, sourceGeneration string, expected contracts.Hold) (contracts.Device, error) {
	lock := a.lane(device)
	lock.Lock()
	defer lock.Unlock()
	var d contracts.Device
	dr, err := a.Store.Get(ctx, "device", device, &d)
	if err != nil {
		return d, err
	}
	guards, err := a.replacementGuard(ctx, device)
	if err != nil {
		return d, err
	}
	matchesSource := (d.Platform == "android" || d.Platform == "harmony") &&
		d.PreparationID == preparation && d.ConnectionGeneration == sourceGeneration && d.BootIdentity != ""
	if d.Platform == "ios" && d.Kind == "physical" {
		control := d.IosAgentControl
		matchesSource = control.State == "ready" && control.WorkspaceID == workspace &&
			control.ControlPreparationID == preparation && control.BootstrapSHA256 == sourceGeneration
	}
	if !matchesSource || preparation == "" || sourceGeneration == "" || d.HoldID != expected.HoldID || d.ActiveInputID != "" && (d.Platform != "harmony" || expected.HoldID == "") {
		return d, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	if expected.HoldID != "" {
		var actual contracts.Hold
		hr, err := a.Store.GetInWorkspace(ctx, "hold", expected.HoldID, workspace, &actual)
		if err != nil {
			return d, err
		}
		if actual.HoldID != expected.HoldID || actual.Epoch != expected.Epoch || actual.SessionID != expected.SessionID || actual.OwnerID != expected.OwnerID || actual.OwnerKind != "run" || actual.DeviceID != device || actual.WorkspaceID != workspace || (actual.State != "active" && actual.State != "needs_attention") || actual.SessionID != d.SessionID || actual.HoldID != d.HoldID || actual.Epoch != d.Epoch {
			return d, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
		}
		var run contracts.Run
		rr, err := a.Store.GetInWorkspace(ctx, "run", actual.OwnerID, workspace, &run)
		if err != nil {
			return d, err
		}
		if run.SealedAt == "" {
			return d, errors.New("RUN_EXECUTION_NOT_CLOSED")
		}
		state, err := a.Store.InputState(ctx, actual.OwnerID, device)
		if err != nil {
			return d, err
		}
		if state.Pending {
			return d, errors.New("NATIVE_INPUT_UNSETTLED")
		}
		if d.Platform == "harmony" {
			if run.RunID != actual.OwnerID || run.WorkspaceID != workspace || !containsString(run.DeviceIDs, device) {
				return d, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
			}
			var execution contracts.ResourceClosure
			er, err := a.Store.GetInWorkspace(ctx, "closure", actual.HoldID+":execution", workspace, &execution)
			if err != nil {
				return d, err
			}
			if execution.ResourceID != actual.HoldID+":execution" || execution.Kind != "device_execution" || execution.OwnerScope != "run" || execution.OwnerID != run.RunID || execution.DeviceID != device || execution.Status != "closed" || execution.ProofRef == "" {
				return d, errors.New("RUN_EXECUTION_NOT_CLOSED")
			}
			guards = append(guards, store.Doc{Kind: "closure", ID: execution.ResourceID, Workspace: workspace, Expected: &er, ReadOnly: true})
			if d.ActiveInputID != "" {
				var input contracts.NativeInput
				ir, err := a.Store.GetInWorkspace(ctx, "input", d.ActiveInputID, workspace, &input)
				if err != nil {
					return d, err
				}
				if input.InputID != d.ActiveInputID || input.OwnerID != run.RunID || input.HoldID != actual.HoldID || input.DeviceID != device || input.SessionID != actual.SessionID || input.Epoch != actual.Epoch || input.CertaintyMode != "native_rpc" || input.Settlement != "interrupted" || !containsString(run.AttemptIDs, input.AttemptID) {
					return d, errors.New("NATIVE_INPUT_UNSETTLED")
				}
				// Retire the original producer while its uncertain input retains the
				// lane. Only a real session/source closure may release that lane.
				guards = append(guards, store.Doc{Kind: "input", ID: input.InputID, Workspace: workspace, Expected: &ir, ReadOnly: true})
			}
		}
		guards = append(guards, store.Doc{Kind: "hold", ID: actual.HoldID, Workspace: workspace, Expected: &hr, ReadOnly: true})
		guards = append(guards, store.Doc{Kind: "run", ID: run.RunID, Workspace: workspace, Expected: &rr, ReadOnly: true})
	}
	var record contracts.PreparationRecord
	pr, err := a.Store.Get(ctx, "preparation", preparation, &record)
	if err != nil {
		return d, err
	}
	if record.DeviceID != device || record.State == "resources_closed" ||
		d.Platform == "ios" && (record.WorkspaceID != workspace || record.Kind != "agent_control" || record.State != "completed") {
		return d, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	if d.Fenced {
		return d, nil
	}
	d.Fenced = true
	d.Control = contracts.DeviceControl{Status: "needs_attention", CheckedAt: store.Now(), Basis: "human-authorized capture source termination owns this connection"}
	guards = append(guards, store.Doc{Kind: "device", ID: device, Value: d, Expected: &dr}, store.Doc{Kind: "preparation", ID: preparation, Workspace: record.WorkspaceID, Expected: &pr, ReadOnly: true})
	event := map[string]any{"preparationId": preparation}
	if d.Platform == "ios" {
		event["iosAgentControlBootstrapSHA256"] = sourceGeneration
	} else {
		event["connectionGeneration"] = sourceGeneration
	}
	err = a.Store.Batch(ctx, guards, "device.capture_source_fenced", device, event)
	return d, err
}

// The formal source stop is admitted once. Its acknowledgement is checkpointed
// before the separate exit read so a failed read can resume without a new stop.
func (a *Authority) closeCaptureSourceResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, closer providers.PreparationCaptureSourceCloser, authorization providers.SourceRetirementAuthorization) (contracts.PreparationRecord, contracts.ResourceClosure, string, func(), error) {
	receiptKey, receiptKind, receiptEvent := sourceAcknowledgementKey, "capture-source-stop", "device.capture_source_stop_acknowledged"
	if authorization.OSRetirement {
		receiptKey, receiptKind, receiptEvent = sourceOSObservationKey, "capture-source-os-retirement", "device.capture_source_os_retired"
	}
	ref, _ := resource.Metadata[receiptKey].(string)
	var receipt providers.SourceTerminationReceipt
	if ref == "" {
		var err error
		ctx = providers.WithSourceRetirementAuthorization(ctx, authorization)
		receipt, err = closer.TerminatePreparationCaptureSource(ctx, r, resource, carrier, func() error {
			return a.PreparationSources.BeforePreparationSourceClose(ctx, r, resource, authorization)
		})
		if err != nil {
			resource, release, failure := a.captureSourceFailureDiagnostic(ctx, r, resource, authorization, "terminate", err)
			return r, resource, "", release, failure
		}
		if receipt.Android == nil || receipt.Android.Basis != "already_exited" {
			body, err := json.Marshal(receipt)
			if err != nil {
				return r, resource, "", nil, err
			}
			persist, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			item, unpin, err := a.Evidence.PutPinned(persist, authorization.WorkspaceID, receiptKind, body)
			if err == nil {
				lock := a.lane(r.DeviceID)
				lock.Lock()
				var current contracts.PreparationRecord
				revision, loadErr := a.Store.GetInWorkspace(persist, "preparation", r.PreparationID, r.WorkspaceID, &current)
				err = loadErr
				if err == nil {
					found := false
					for i, value := range current.Resources {
						if value.ResourceID != resource.ResourceID {
							continue
						}
						if value.Kind != resource.Kind || value.OwnerID != resource.OwnerID || value.DeviceID != resource.DeviceID || value.Status == "closed" || value.Metadata[receiptKey] != nil {
							err = errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
							break
						}
						if value.Metadata == nil {
							value.Metadata = map[string]any{}
						}
						value.Metadata[receiptKey] = item.EvidenceID
						value.Metadata["captureSourceCaptureId"] = authorization.CaptureID
						current.Resources[i], resource, found = value, value, true
					}
					if err == nil && !found {
						err = errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
					}
					if err == nil {
						err = a.commitPreparation(persist, current, revision, nil, receiptEvent)
						r = current
					}
				}
				lock.Unlock()
				unpin()
			}
			done()
			if err != nil {
				return r, resource, "", nil, err
			}
		}
	} else {
		if (r.BaseDevice.Platform == "android" || authorization.OSRetirement) && resource.Metadata["captureSourceCaptureId"] != authorization.CaptureID {
			return r, resource, "", nil, errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
		}
		raw, _, release, err := a.Evidence.ReadOwned(ctx, ref, authorization.WorkspaceID)
		if err != nil {
			return r, resource, "", nil, err
		}
		err = contracts.DecodeJSON(raw, &receipt)
		release()
		if err != nil {
			return r, resource, "", nil, errors.New("NETWORK_CAPTURE_SOURCE_TERMINATION_INVALID")
		}
	}
	ctx = providers.WithSourceRetirementAuthorization(ctx, authorization)
	result := receipt
	if receipt.Android != nil && receipt.Android.Basis == "already_exited" {
		if receipt.Android.StopAcknowledged || !receipt.ProcessExited || receipt.PlatformState != "disconnected" || receipt.ObservedAt == "" {
			return r, resource, "", nil, errors.New("ANDROID_CAPTURE_SOURCE_RECEIPT_INVALID")
		}
	} else {
		var err error
		result, err = closer.ObservePreparationCaptureSource(ctx, r, resource, carrier, receipt)
		if err != nil {
			resource, release, failure := a.captureSourceFailureDiagnostic(ctx, r, resource, authorization, "observe", err)
			return r, resource, "", release, failure
		}
	}
	body, err := json.Marshal(result)
	if err != nil {
		return r, resource, "", nil, err
	}
	persist, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	// Transfer the publication pin to the caller until resource.ProofRef has
	// committed. The active capture then owns retention of this exact receipt.
	item, release, err := a.Evidence.PutPinned(persist, authorization.WorkspaceID, "capture-source-termination", body)
	return r, resource, item.EvidenceID, release, err
}

// Unlike the final runner archive, a refused preflight is checkpointed while
// producers remain owned. The caller transfers this pin through its existing
// unresolved-resource CAS and releases it on either commit or failure.
func (a *Authority) captureSourceFailureDiagnostic(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, authorization providers.SourceRetirementAuthorization, phase string, original error) (contracts.ResourceClosure, func(), error) {
	var failure *providers.CaptureSourceDiagnosticError
	if !errors.As(original, &failure) {
		return a.captureSourceCommandDiagnostic(ctx, r, resource, authorization, phase, original)
	}
	resource, releaseCommand, original := a.captureSourceCommandDiagnostic(ctx, r, resource, authorization, phase, original)
	diagnostic := failure.Diagnostic
	var refs []any
	switch existing := resource.Metadata["diagnosticEvidence"].(type) {
	case nil:
	case []any:
		refs = existing
	case []providers.PreparationDiagnosticReference:
		for _, ref := range existing {
			refs = append(refs, ref)
		}
	default:
		return resource, releaseCommand, errors.Join(original, errors.New("PREPARATION_DIAGNOSTICS_REFERENCE_INVALID"))
	}
	if _, err := evidence.MetadataSizeBound([]any{json.RawMessage(diagnostic.Bytes), refs}); err != nil {
		return resource, releaseCommand, errors.Join(original, err)
	}
	persist, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	item, release, err := a.Evidence.PutPinned(persist, r.WorkspaceID, diagnostic.Kind, diagnostic.Bytes)
	if err != nil {
		return resource, releaseCommand, errors.Join(original, err)
	}
	metadata := maps.Clone(diagnostic.Metadata)
	metadata["preparationId"], metadata["resourceId"], metadata["captureId"], metadata["sourceRequestId"], metadata["phase"] = r.PreparationID, resource.ResourceID, authorization.CaptureID, authorization.RequestID, phase
	ref := providers.PreparationDiagnosticReference{EvidenceID: item.EvidenceID, Kind: item.Kind, SHA256: item.Hash, Metadata: metadata}
	resource.Metadata = maps.Clone(resource.Metadata)
	if resource.Metadata == nil {
		resource.Metadata = map[string]any{}
	}
	resource.Metadata["diagnosticEvidence"] = append(append([]any(nil), refs...), ref)
	return resource, func() {
		release()
		if releaseCommand != nil {
			releaseCommand()
		}
	}, original
}
