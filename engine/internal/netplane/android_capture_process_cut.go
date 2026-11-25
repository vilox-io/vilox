package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// A completed execution-process close can leave a native VPN Stop without a
// reply or a final journal. Observe the actual cut without changing the
// original operation, evidence cursor, attempt or Run assignment.
func (s *AndroidCaptureService) closeAfterCaptureProcessExit(ctx context.Context, r androidCaptureRecord) (bool, error) {
	c := r.Capture
	if r.Ownership.Kind != "attempt" || !r.Pending || r.LastKind != "stop" ||
		c.StopIntent.RequestID == "" || c.StopIntent.RequestID != r.LastRequestID || r.SourceRetirement != nil {
		return false, nil
	}
	n := s.n
	prep, sourceGuards, err := n.captureNativeSource(ctx, c.WorkspaceID, r.Device)
	if err != nil {
		return false, err
	}
	source, err := captureNativeProcess(prep)
	if err != nil || prep.PreparationID != c.Owner.PreparationID {
		return false, errors.Join(err, errors.New("ANDROID_CAPTURE_PROCESS_OWNER_CHANGED"))
	}
	if source.Status != "closed" {
		return false, nil
	}
	// Bind the preparation's process closure to the exact independent ledger
	// entry as well. A closed transport or launcher alone cannot retire a VPN.
	var ledger contracts.ResourceClosure
	rev, err := n.DB.GetInWorkspace(ctx, "closure", source.ResourceID, c.WorkspaceID, &ledger)
	if err != nil || source.ProofRef == "" || !reflect.DeepEqual(source, ledger) {
		return false, errors.Join(err, errors.New("ANDROID_CAPTURE_SOURCE_PROCESS_CLOSURE_REQUIRED"))
	}
	var current contracts.Device
	if _, err = n.DB.Get(ctx, "device", c.Owner.DeviceID, &current); err != nil {
		return false, err
	}
	// A reattach can rotate the connection generation without replacing
	// the captured process. Match the current generation to its admitted
	// preparation and keep the original execution session and hold pinned.
	candidate := prep.CandidateDevice
	if !current.Fenced || current.ActiveInputID != "" || current.HoldID != r.Ownership.Client.ClientGeneration ||
		current.PreparationID != r.Device.PreparationID || current.SessionID != r.Device.SessionID || current.Epoch != r.Device.Epoch ||
		current.DeviceID != r.Device.DeviceID || current.Platform != "android" || current.Kind != r.Device.Kind ||
		current.PlatformIdentityRef != r.Device.PlatformIdentityRef || current.BootIdentity != r.Device.BootIdentity ||
		candidate.SessionID != current.SessionID || candidate.ConnectionGeneration == "" || candidate.ConnectionGeneration != current.ConnectionGeneration {
		return false, errors.New("ANDROID_CAPTURE_PROCESS_OWNER_CHANGED")
	}
	var hold contracts.Hold
	holdRev, err := n.DB.GetInWorkspace(ctx, "hold", current.HoldID, c.WorkspaceID, &hold)
	if err != nil || hold.HoldID != current.HoldID || hold.OwnerKind != "run" || hold.OwnerID != r.Ownership.RunID ||
		hold.DeviceID != current.DeviceID || hold.SessionID != current.SessionID || hold.Epoch != current.Epoch || hold.State == "released" {
		return false, errors.Join(err, errors.New("ANDROID_CAPTURE_PROCESS_OWNER_CHANGED"))
	}
	observer, ok := s.config.Adapter.(interface {
		ObserveClosedCaptureProcess(context.Context, contracts.PreparationRecord, contracts.Device, contracts.ResourceClosure) (map[string]string, error)
	})
	if !ok || n.Evidence == nil {
		return false, errors.New("ANDROID_CAPTURE_SOURCE_PROOF_UNAVAILABLE")
	}
	observed, err := observer.ObserveClosedCaptureProcess(ctx, prep, current, source)
	if err != nil {
		return false, err
	}
	if err = n.closeAndroidCaptureObservers(ctx, c.WorkspaceID, c.CaptureID); err != nil {
		return false, err
	}
	proof, err := json.Marshal(map[string]any{
		"owner": r.Plan.Owner, "stopRequestId": c.StopIntent.RequestID, "processClosure": source, "observations": observed,
	})
	if err != nil {
		return false, err
	}
	persist, cancel := capturePersistence(ctx)
	defer cancel()
	evidence, release, err := n.Evidence.PutPinned(persist, c.WorkspaceID, "android-capture-process-cut", proof)
	if err != nil {
		return false, err
	}
	defer release()
	n.mu.Lock()
	defer n.mu.Unlock()
	latest, captureRev, err := s.record(persist, c.WorkspaceID, c.CaptureID)
	if err != nil || captureHash(latest) != captureHash(r) {
		return false, errors.Join(err, store.ErrConflict)
	}
	docs, err := s.operationGuardsLocked(persist, r, true)
	if err != nil {
		return false, err
	}
	root, err := n.retireCaptureRootDocs(persist, c.WorkspaceID, c.CaptureID, c.Owner.Generation)
	if err != nil {
		return false, err
	}
	var owner androidCaptureOwner
	ownerRev, err := n.DB.Get(persist, "android_capture_owner", current.DeviceID, &owner)
	if err != nil || owner.CaptureID != c.CaptureID || owner.WorkspaceID != c.WorkspaceID {
		return false, errors.Join(err, errors.New("ANDROID_CAPTURE_DEVICE_OWNER_CHANGED"))
	}
	var closure contracts.ResourceClosure
	closureRev, err := n.DB.GetInWorkspace(persist, "closure", c.ResourceID, c.WorkspaceID, &closure)
	if err != nil {
		return false, err
	}
	r.Capture.State, r.Capture.ProofRef, r.Capture.UpdatedAt, r.Pending = "closed", evidence.EvidenceID, store.Now(), false
	closure.Status, closure.ProofRef, closure.Reason = "closed", evidence.EvidenceID, "owned process and VPN absent; original Stop and journal unchanged"
	owner.CaptureID, owner.WorkspaceID = "", ""
	// Replace the two ownership read guards with writes under those revisions,
	// and retain the preparation revisions taken before the OS reads.
	for i, doc := range docs {
		switch doc.Kind {
		case "android_capture_owner":
			docs[i] = store.Doc{Kind: doc.Kind, ID: doc.ID, Expected: &ownerRev, Value: owner}
		case "closure":
			docs[i] = store.Doc{Kind: doc.Kind, ID: doc.ID, Workspace: doc.Workspace, Expected: &closureRev, Value: closure}
		case "preparation":
			for _, guard := range sourceGuards {
				if guard.ID == doc.ID {
					docs[i] = guard
					break
				}
			}
		}
	}
	docs = append(docs, root...)
	docs = append(docs, store.DeviceBindingGuard(current),
		store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: c.WorkspaceID, Expected: &holdRev, ReadOnly: true},
		store.Doc{Kind: "closure", ID: source.ResourceID, Workspace: c.WorkspaceID, Expected: &rev, ReadOnly: true},
		store.Doc{Kind: "android_capture", ID: c.CaptureID, Workspace: c.WorkspaceID, Expected: &captureRev, Value: r})
	gap := captureGap(r, "native_journal_unavailable_after_process_exit")
	gap["sourceTerminationProofRef"] = evidence.EvidenceID
	err = n.DB.Batch(persist, docs, "network.capture_gap", c.BindingID, gap)
	return err == nil, err
}
