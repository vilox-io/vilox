package authority

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

const sourceAcknowledgementKey = "sourceTerminationAcknowledgementRef"

// Source termination reserves the same device lane used by Hold acquisition.
// No native IO occurs here; a later failure leaves an explicit cleanup fence,
// never a window in which an input can race the shared Mobile source stop.
func (a *Authority) FencePreparationCaptureSource(ctx context.Context, workspace, device, preparation, generation string, expected contracts.Hold) (contracts.Device, error) {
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
	if (d.Platform != "harmony" && d.Platform != "android") || d.PreparationID != preparation || d.ConnectionGeneration != generation || generation == "" || d.BootIdentity == "" || d.HoldID != expected.HoldID || d.ActiveInputID != "" {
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
		guards = append(guards, store.Doc{Kind: "hold", ID: actual.HoldID, Workspace: workspace, Expected: &hr, ReadOnly: true})
		guards = append(guards, store.Doc{Kind: "run", ID: run.RunID, Workspace: workspace, Expected: &rr, ReadOnly: true})
	}
	var record contracts.PreparationRecord
	pr, err := a.Store.Get(ctx, "preparation", preparation, &record)
	if err != nil {
		return d, err
	}
	if record.DeviceID != device || record.State == "resources_closed" {
		return d, errors.New("NETWORK_CAPTURE_SOURCE_CONTROLLER_MISMATCH")
	}
	if d.Fenced {
		return d, nil
	}
	d.Fenced = true
	d.Control = contracts.DeviceControl{Status: "needs_attention", CheckedAt: store.Now(), Basis: "human-authorized capture source termination owns this connection"}
	guards = append(guards, store.Doc{Kind: "device", ID: device, Value: d, Expected: &dr}, store.Doc{Kind: "preparation", ID: preparation, Workspace: record.WorkspaceID, Expected: &pr, ReadOnly: true})
	err = a.Store.Batch(ctx, guards, "device.capture_source_fenced", device, map[string]any{"preparationId": preparation, "connectionGeneration": generation})
	return d, err
}

// The formal source stop is admitted once. Its acknowledgement is checkpointed
// before the separate exit read so a failed read can resume without a new stop.
func (a *Authority) closeCaptureSourceResource(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device, closer providers.PreparationCaptureSourceCloser, authorization providers.SourceRetirementAuthorization) (contracts.PreparationRecord, contracts.ResourceClosure, string, func(), error) {
	ref, _ := resource.Metadata[sourceAcknowledgementKey].(string)
	var receipt providers.SourceTerminationReceipt
	if ref == "" {
		var err error
		ctx = providers.WithSourceRetirementAuthorization(ctx, authorization)
		receipt, err = closer.TerminatePreparationCaptureSource(ctx, r, resource, carrier, func() error {
			return a.PreparationSources.BeforePreparationSourceClose(ctx, r, resource, authorization)
		})
		if err != nil {
			resource, release, failure := a.captureSourceCommandDiagnostic(ctx, r, resource, authorization, "terminate", err)
			return r, resource, "", release, failure
		}
		if receipt.Android == nil || receipt.Android.Basis != "already_exited" {
			body, err := json.Marshal(receipt)
			if err != nil {
				return r, resource, "", nil, err
			}
			persist, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			item, unpin, err := a.Evidence.PutPinned(persist, authorization.WorkspaceID, "capture-source-stop", body)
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
						if value.Kind != resource.Kind || value.OwnerID != resource.OwnerID || value.DeviceID != resource.DeviceID || value.Status == "closed" || value.Metadata[sourceAcknowledgementKey] != nil {
							err = errors.New("NETWORK_CAPTURE_SOURCE_OWNER_CHANGED")
							break
						}
						if value.Metadata == nil {
							value.Metadata = map[string]any{}
						}
						value.Metadata[sourceAcknowledgementKey] = item.EvidenceID
						value.Metadata["captureSourceCaptureId"] = authorization.CaptureID
						current.Resources[i], resource, found = value, value, true
					}
					if err == nil && !found {
						err = errors.New("NETWORK_CAPTURE_SOURCE_RESOURCE_REQUIRED")
					}
					if err == nil {
						err = a.commitPreparation(persist, current, revision, nil, "device.capture_source_stop_acknowledged")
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
		if r.BaseDevice.Platform == "android" && resource.Metadata["captureSourceCaptureId"] != authorization.CaptureID {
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
			resource, release, failure := a.captureSourceCommandDiagnostic(ctx, r, resource, authorization, "observe", err)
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
