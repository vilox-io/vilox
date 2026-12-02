package authority

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
)

const sourceAcknowledgementKey = "sourceTerminationAcknowledgementRef"
const sourceOSObservationKey = "sourceOSRetirementObservationRef"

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
						if value.Kind != resource.Kind || value.Status == "closed" || value.Metadata[receiptKey] != nil {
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
