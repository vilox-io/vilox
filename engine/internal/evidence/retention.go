package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

type limits struct {
	Quota int64
	Days  int
}

func (s *Store) limits(ctx context.Context, workspace string) (limits, error) {
	l := limits{Quota: 20 << 30, Days: 7}
	var w contracts.Workspace
	if _, e := s.DB.Get(ctx, "workspace", workspace, &w); e != nil {
		if errors.Is(e, store.ErrNotFound) {
			return l, nil
		}
		return l, e
	}
	if value, ok := w.Evidence["maxBytes"].(string); ok {
		n, e := strconv.ParseInt(value, 10, 64)
		if e != nil || n < 1<<20 {
			return l, errors.New("INVALID_EVIDENCE_QUOTA")
		}
		l.Quota = n
	}
	if declared, exists := w.Evidence["retentionDays"]; exists {
		value, ok := contracts.JSONInteger(declared)
		if !ok || value < 1 || value > 3650 {
			return l, errors.New("INVALID_EVIDENCE_RETENTION")
		}
		l.Days = int(value)
	}

	return l, nil
}

type ViewLease struct {
	LeaseID     string   `json:"leaseId"`
	Workspace   string   `json:"workspaceId"`
	Principal   string   `json:"principal"`
	RunID       string   `json:"runId"`
	EvidenceIDs []string `json:"evidenceIds"`
	Expires     string   `json:"expiresAt"`
}

func (s *Store) OpenView(ctx context.Context, workspace, principal, runID string, report any) (ViewLease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	refs := map[string]bool{}
	raw, _ := json.Marshal(report)
	var object any
	json.Unmarshal(raw, &object)
	findRefs(object, refs)
	ids := []string{}
	for id := range refs {
		ids = append(ids, id)
	}
	rows, e := s.DB.List(ctx, "view_lease", workspace)
	if e != nil {
		return ViewLease{}, e
	}
	active := 0
	for _, raw := range rows {
		var lease ViewLease
		if json.Unmarshal(raw, &lease) == nil && lease.Principal == principal {
			expiry, _ := time.Parse(time.RFC3339Nano, lease.Expires)
			if expiry.After(time.Now()) {
				active++
			}
		}
	}
	if active >= 8 {
		return ViewLease{}, errors.New("REPORT_VIEW_LEASE_BUDGET")
	}
	lease := ViewLease{LeaseID: store.ID("view"), Workspace: workspace, Principal: principal, RunID: runID, EvidenceIDs: ids, Expires: time.Now().Add(90 * time.Second).UTC().Format(time.RFC3339Nano)}
	return lease, s.DB.Put(ctx, "view_lease", lease.LeaseID, workspace, lease)
}
func (s *Store) RenewView(ctx context.Context, workspace, principal, id string, close bool) (ViewLease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var lease ViewLease
	if _, e := s.DB.Get(ctx, "view_lease", id, &lease); e != nil {
		return lease, e
	}
	if lease.Workspace != workspace || lease.Principal != principal {
		return lease, errors.New("FORBIDDEN")
	}
	expiry, _ := time.Parse(time.RFC3339Nano, lease.Expires)
	if !close && time.Now().After(expiry) {
		return lease, errors.New("VIEW_LEASE_EXPIRED")
	}
	lease.Expires = time.Now().Add(90 * time.Second).UTC().Format(time.RFC3339Nano)
	if close {
		lease.Expires = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return lease, s.DB.Put(ctx, "view_lease", id, workspace, lease)
}
func (s *Store) protected(ctx context.Context, workspace string, now time.Time) (map[string]bool, error) {
	protected := map[string]bool{}
	for id, count := range s.refs {
		if count > 0 {
			protected[id] = true
		}
	}
	// Earlier attempts still belong to a live run. Their evidence must survive
	// quota collection until the run can seal its complete evidence manifest.
	runs, err := s.DB.List(ctx, "run", workspace)
	if err != nil {
		return nil, err
	}
	activeRuns := map[string]bool{}
	for _, raw := range runs {
		var run contracts.Run
		if err = json.Unmarshal(raw, &run); err != nil {
			return nil, err
		}
		if run.SealedAt != "" {
			continue
		}
		activeRuns[run.RunID] = true
		for _, id := range run.AttemptIDs {
			var attempt any
			if _, err = s.DB.Get(ctx, "attempt", id, &attempt); err != nil {
				return nil, err
			}
			findRefs(attempt, protected)
		}
	}
	if err := s.protectAndroidSourceRetirement(ctx, workspace, protected); err != nil {
		return nil, err
	}
	if err := s.protectIOSPacketSourceRetirement(ctx, workspace, protected); err != nil {
		return nil, err
	}
	if err := s.protectHarmonySourceRetirement(ctx, workspace, protected); err != nil {
		return nil, err
	}
	if err := s.protectTransportEvidence(ctx, workspace, activeRuns, protected); err != nil {
		return nil, err
	}
	// All captures belong to their existing hold, including read-only waits
	// and the final result-to-attempt handoff. No per-operation retention owner
	// or separate lease is needed.
	observationRefs, err := s.DB.LiveObservationEvidenceRefs(ctx, workspace)
	if err != nil {
		return nil, err
	}
	for _, id := range observationRefs {
		protected[id] = true
	}
	for _, kind := range []string{"baseline", "view_lease", "network_decoder_context"} {
		rows, e := s.DB.List(ctx, kind, workspace)
		if e != nil {
			return nil, e
		}
		for _, raw := range rows {
			if kind == "view_lease" {
				var lease ViewLease
				if json.Unmarshal(raw, &lease) != nil {
					return nil, errors.New("VIEW_LEASE_CORRUPT")
				}
				expiry, _ := time.Parse(time.RFC3339Nano, lease.Expires)
				if expiry.Before(now) {
					continue
				}
			}
			var value any
			if e = json.Unmarshal(raw, &value); e != nil {
				return nil, e
			}
			findRefs(value, protected)
		}
	}
	// A recording owns its boundary proofs before any archive exists. Keep
	// them through a live/stopping recording and the ordinary retention of a
	// terminal boundary or archive, including incomplete/cancelled recordings.
	// Otherwise quota collection can erase the cut while Stop awaits responses.
	recordings, err := s.DB.List(ctx, "network_recording", workspace)
	if err != nil {
		return nil, err
	}
	for _, raw := range recordings {
		var recording contracts.NetworkRecording
		if err := json.Unmarshal(raw, &recording); err != nil {
			return nil, err
		}
		if recording.State == "recording" {
			for _, ref := range recording.EvidenceRefs {
				protected[ref] = true
			}
			continue
		}
		if recording.ArchiveEvidenceID == "" {
			for _, ref := range recording.EvidenceRefs {
				var item contracts.EvidenceItem
				if _, err := s.DB.GetInWorkspace(ctx, "evidence", ref, workspace, &item); errors.Is(err, store.ErrNotFound) {
					continue
				} else if err != nil {
					return nil, err
				}
				if item.Kind != "network_recording_boundary" || item.Availability != "available" {
					continue
				}
				expires, err := time.Parse(time.RFC3339Nano, item.ExpiresAt)
				if err != nil {
					return nil, err
				}
				if expires.After(now) {
					for _, id := range recording.EvidenceRefs {
						protected[id] = true
					}
					break
				}
			}
			continue
		}
		var archive contracts.EvidenceItem
		if _, err := s.DB.GetInWorkspace(ctx, "evidence", recording.ArchiveEvidenceID, workspace, &archive); errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		expires, err := time.Parse(time.RFC3339Nano, archive.ExpiresAt)
		if err != nil {
			return nil, err
		}
		if !expires.After(now) {
			continue
		}
		protected[archive.EvidenceID] = true
		for _, ref := range recording.EvidenceRefs {
			protected[ref] = true
		}
	}
	// A manual traffic snapshot keeps its referenced evidence reachable after
	// the live session advances to another binding. Retention still applies.
	snapshots, err := s.DB.List(ctx, "manual_network_snapshot", workspace)
	if err != nil {
		return nil, err
	}
	for _, raw := range snapshots {
		var snapshot struct {
			WorkspaceID string `json:"workspaceId"`
			ExpiresAt   string `json:"expiresAt"`
		}
		if err = json.Unmarshal(raw, &snapshot); err != nil {
			return nil, err
		}
		expires, err := time.Parse(time.RFC3339Nano, snapshot.ExpiresAt)
		if err != nil || snapshot.WorkspaceID != workspace {
			return nil, errors.New("NETWORK_SNAPSHOT_CORRUPT")
		}
		if !expires.After(now) {
			continue
		}
		refs := map[string]bool{}
		var value any
		if err = json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		findRefs(value, refs)
		for id := range refs {
			var item contracts.EvidenceItem
			if _, err = s.DB.Get(ctx, "evidence", id, &item); errors.Is(err, store.ErrNotFound) {
				continue
			} else if err != nil {
				return nil, err
			}
			if item.WorkspaceID != workspace {
				return nil, errors.New("NETWORK_SNAPSHOT_EVIDENCE_SCOPE_MISMATCH")
			}
			expires, err := time.Parse(time.RFC3339Nano, item.ExpiresAt)
			if err != nil {
				return nil, err
			}
			if !expires.After(now) {
				continue
			}
			protected[id] = true
		}
	}
	return protected, nil
}

// Immutable transport events bridge publication to the existing attempt/report
// owner. Active source associations retain their original binding receipts,
// including after rules rotation. Once retired, ordinary run/manual ownership,
// evidence expiry/quota and explicit report-view leases apply.
func (s *Store) protectTransportEvidence(ctx context.Context, workspace string, activeRuns, protected map[string]bool) error {
	bindings, err := s.DB.List(ctx, "binding", workspace)
	if err != nil {
		return err
	}
	// An active source can outlive its sealed birth rules binding. Protect
	// the original receipts and every explicitly associated rules binding;
	// never relabel those receipts with the current request's owner.
	sources, err := s.DB.ActiveNetworkBindingSources(ctx, workspace)
	if err != nil {
		return err
	}
	sourceBindings := map[string]bool{}
	for _, source := range sources {
		for _, identity := range []struct{ id, revision string }{
			{source.BindingID, source.RulesGeneration},
			{source.SourceBindingID, source.SourceRulesGeneration},
		} {
			var binding contracts.Binding
			if _, err := s.DB.GetInWorkspace(ctx, "binding", identity.id, workspace, &binding); err != nil {
				return err
			}
			if binding.BindingID != identity.id || binding.Revision != identity.revision || binding.SessionID != source.SessionID ||
				binding.DeviceID != source.DeviceID || binding.OwnerScope != source.OwnerScope || binding.OwnerID != source.OwnerID || binding.AttemptID != source.AttemptID {
				return errors.New("NETWORK_BINDING_SOURCE_OWNER_CHANGED")
			}
			sourceBindings[binding.BindingID] = true
		}
	}
	for _, raw := range bindings {
		var binding contracts.Binding
		if err := contracts.DecodeJSON(raw, &binding); err != nil {
			return err
		}
		active := sourceBindings[binding.BindingID] || binding.OwnerScope == "run" && activeRuns[binding.OwnerID]
		manual := !sourceBindings[binding.BindingID] && binding.OwnerScope == "manual" && binding.State != "sealed"
		if !active && !manual {
			continue
		}
		page, through, more, err := s.DB.NetworkTransportEvidencePage(ctx, workspace, binding.BindingID, 0, 0, 100)
		if err != nil {
			return err
		}
		gapRefs, err := s.captureGapEvidenceRefs(ctx, workspace, binding)
		if err != nil {
			return err
		}
		hostRefs, err := s.hostCaptureCursorEvidenceRefs(ctx, workspace, binding)
		if err != nil {
			return err
		}
		if len(page) == 0 && len(gapRefs) == 0 && len(hostRefs) == 0 {
			continue // Unrelated bindings introduce no new retention prerequisite.
		}
		if manual {
			var session contracts.NetworkSession
			if _, err := s.DB.GetInWorkspace(ctx, "network_session", binding.SessionID, workspace, &session); err != nil {
				return err
			}
			active = session.SessionID == binding.SessionID && session.DeviceID == binding.DeviceID && binding.OwnerID == session.SessionID && session.State != "ended"
		}
		if !active {
			continue
		}
		var flowCursor int64
		for {
			changes, next, more, err := s.DB.NetworkFlowChanges(ctx, workspace, binding.BindingID, flowCursor, 100)
			if err != nil {
				return err
			}
			for _, change := range changes {
				var flow contracts.Flow
				if err := contracts.DecodeJSON(change.Body, &flow); err != nil {
					return err
				}
				source, err := s.DB.GetNetworkFlowSource(ctx, workspace, flow.FlowID)
				if errors.Is(err, store.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				if source.HTTP2OriginEvidenceRef != "" {
					protected[source.HTTP2OriginEvidenceRef] = true
				}
			}
			flowCursor = next
			if !more {
				break
			}
		}
		for _, ref := range gapRefs {
			protected[ref] = true
		}
		for _, ref := range hostRefs {
			protected[ref] = true
		}
		var after int64
		for {
			for _, event := range page {
				// The same original-binding root retains successful native terminal
				// receipts as well as host receipts/chunks. Their reference revision is
				// published with the journal cursor; no gap or later read creates a root.
				if !event.Record.MatchesBinding(workspace, binding) {
					return errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: retention.protectTransportEvidence.1")
				}
				for _, ref := range event.Record.EvidenceRefs {
					protected[ref] = true
				}
				after = event.Sequence
			}
			if !more {
				break
			}
			page, _, more, err = s.DB.NetworkTransportEvidencePage(ctx, workspace, binding.BindingID, after, through, 100)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// Source events precede any recording or complete TCP terminal. Their cursor
// is a retention root only while its existing binding/source/run is protected.
func (s *Store) hostCaptureCursorEvidenceRefs(ctx context.Context, workspace string, binding contracts.Binding) ([]string, error) {
	sources, err := s.DB.NetworkBindingSources(ctx, workspace, binding.BindingID)
	if err != nil {
		return nil, err
	}
	roots := map[string]bool{}
	for _, source := range sources {
		if source.SourceKind != store.NetworkSourceHostCapture {
			continue
		}
		if source.SessionID != binding.SessionID || source.DeviceID != binding.DeviceID || source.RulesGeneration != binding.Revision ||
			source.OwnerScope != binding.OwnerScope || source.OwnerID != binding.OwnerID || source.AttemptID != binding.AttemptID ||
			source.CaptureID == "" || source.SourceGeneration == "" {
			return nil, errors.New("HOST_CAPTURE_CURSOR_RETENTION_OWNER_CHANGED")
		}
		roots[source.CaptureID+":"+source.SourceGeneration] = true
	}
	if len(roots) == 0 {
		return nil, nil
	}
	cursors, err := s.DB.List(ctx, "host_capture_source_cursor", workspace)
	if err != nil {
		return nil, err
	}
	refs := map[string]bool{}
	for _, raw := range cursors {
		var cursor struct {
			SessionID, CaptureID, Generation string
		}
		if err := contracts.DecodeJSON(raw, &cursor); err != nil {
			return nil, err
		}
		if !roots[cursor.CaptureID+":"+cursor.Generation] {
			continue
		}
		if cursor.SessionID != binding.SessionID {
			return nil, errors.New("HOST_CAPTURE_CURSOR_RETENTION_OWNER_CHANGED")
		}
		var value any
		if err := contracts.DecodeJSON(raw, &value); err != nil {
			return nil, err
		}
		findRefs(value, refs)
	}
	result := make([]string, 0, len(refs))
	for ref := range refs {
		result = append(result, ref)
	}
	return result, nil
}

// A live binding must retain its original phase facts until a closed recording
// can carry their refs. After the owner retires, sealed recordings and report
// leases keep their ordinary explicit references; history is not a permanent root.
func (s *Store) captureGapEvidenceRefs(ctx context.Context, workspace string, binding contracts.Binding) ([]string, error) {
	sequence, err := s.DB.Seq(ctx)
	if err != nil {
		return nil, err
	}
	through, err := strconv.ParseInt(sequence, 10, 64)
	if err != nil {
		return nil, err
	}
	refs := []string{}
	var cursor int64
	for {
		page, err := s.DB.NetworkCaptureGapPage(ctx, workspace, binding.BindingID, 0, through, cursor)
		if err != nil {
			return nil, err
		}
		for _, event := range page {
			cursor = event.Sequence
			var gap struct {
				SessionID         string `json:"sessionId"`
				BindingID         string `json:"bindingId"`
				DeviceID          string `json:"deviceId"`
				Generation        string `json:"generation"`
				EvidenceRef       string `json:"tlsPreapplicationEvidenceRef"`
				NativeEvidenceRef string `json:"nativePreapplicationEvidenceRef"`
				BindingRevision   string `json:"bindingRevision"`
			}
			if err := contracts.DecodeJSON(event.Body, &gap); err != nil {
				return nil, err
			}
			if gap.EvidenceRef == "" && gap.NativeEvidenceRef == "" {
				continue
			}
			if gap.SessionID != binding.SessionID || gap.BindingID != binding.BindingID || gap.DeviceID != binding.DeviceID ||
				gap.EvidenceRef != "" && gap.Generation != binding.Revision || gap.NativeEvidenceRef != "" && gap.BindingRevision != binding.Revision {
				return nil, errors.New("NETWORK_TRANSPORT_OWNER_CHANGED: retention.captureGapEvidenceRefs.1")
			}
			if gap.EvidenceRef != "" {
				refs = append(refs, gap.EvidenceRef)
			}
			if gap.NativeEvidenceRef != "" {
				refs = append(refs, gap.NativeEvidenceRef)
			}
		}
		if len(page) < 100 {
			return refs, nil
		}
	}
}

func (s *Store) makeRoom(ctx context.Context, workspace, incomingHash string, needed int64, now time.Time, force bool) error {
	limits, err := s.limits(ctx, workspace)
	if err != nil {
		return err
	}
	if err := s.DB.EvidenceRetentionConfirmed(ctx, workspace); err != nil {
		return err
	}
	pressure := func() (bool, error) {
		usage, err := s.DB.EvidenceUsage(ctx, workspace)
		if err != nil {
			return false, err
		}
		additional := needed
		if incomingHash != "" {
			if pending := s.DB.EvidenceState().PendingWorkspaceObjects[workspace][incomingHash]; pending != nil {
				additional = 0
			} else {
				additional, err = s.DB.EvidenceAdditionalBytes(ctx, workspace, incomingHash, needed)
			}
			if err != nil {
				return false, err
			}
		}
		reserved := s.DB.EvidenceState().PendingWorkspaceBytes[workspace]
		return usage > limits.Quota || reserved > limits.Quota-usage || additional > limits.Quota-usage-reserved, nil
	}
	var protected map[string]bool
	var referenceRevision int64
	ensureProtected := func() error {
		if protected != nil {
			return nil
		}
		referenceRevision, err = s.DB.EvidenceReferenceRevision(ctx, workspace)
		if err != nil {
			return err
		}
		protected, err = s.protected(ctx, workspace, now)
		return err
	}
	for _, quota := range []bool{false, true} {
		if quota {
			over, err := pressure()
			if err != nil {
				return err
			}
			if !force || !over {
				break
			}
		}
		afterOrder, afterID := int64(0), ""
		for {
			candidates, err := s.DB.EvidenceCandidates(ctx, workspace, now, quota, afterOrder, afterID, 128)
			if err != nil {
				return err
			}
			if len(candidates) == 0 {
				break
			}
			if err = ensureProtected(); err != nil {
				return err
			}
			for _, candidate := range candidates {
				item := candidate.Item
				afterOrder, afterID = candidate.Order, item.EvidenceID
				if protected[item.EvidenceID] {
					continue
				}
				if quota {
					over, err := pressure()
					if err != nil {
						return err
					}
					if !over {
						return nil
					}
				}
				item.Availability = "expired"
				if err = s.DB.BatchEvidence(ctx, []store.Doc{{Kind: "evidence", ID: item.EvidenceID, Workspace: workspace, Value: item, Expected: &candidate.Revision}}, "evidence.updated", item.EvidenceID, nil, store.EvidenceGuard{Workspace: workspace, ReferenceRevision: &referenceRevision, CollectObjects: []string{item.Hash}}); err != nil {
					return err
				}
			}
		}
	}
	over, err := pressure()
	if err != nil {
		return err
	}
	if needed > 0 && over {
		return store.ErrEvidenceQuota
	}
	return nil
}

// A sealed run can still own a live source-closure transaction. Keep only its
// exact acknowledgement/proof reachable until both preparation and owner have
// closed; history is not a permanent evidence root.
func (s *Store) protectAndroidSourceRetirement(ctx context.Context, workspace string, protected map[string]bool) error {
	rows, err := s.DB.List(ctx, "android_capture", workspace)
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var record struct {
			Capture contracts.AndroidNetworkCapture `json:"capture"`
			Source  *struct {
				RequestID  string                                           `json:"requestId"`
				Input      contracts.NetworkCaptureSourceTerminationRequest `json:"input"`
				ResourceID string                                           `json:"sourceResourceId"`
				ProofRef   string                                           `json:"proofRef"`
				Hold       contracts.Hold                                   `json:"hold"`
			} `json:"sourceRetirement"`
		}
		if err = contracts.DecodeJSON(raw, &record); err != nil {
			return err
		}
		q := record.Source
		if q == nil {
			continue
		}
		if q.RequestID == "" || q.ResourceID == "" || q.Input.PreparationID != record.Capture.Owner.PreparationID || record.Capture.WorkspaceID != workspace {
			return errors.New("CAPTURE_SOURCE_RETENTION_OWNER_CHANGED")
		}
		var prep contracts.PreparationRecord
		if _, err = s.DB.Get(ctx, "preparation", q.Input.PreparationID, &prep); err != nil {
			return err
		}
		if prep.DeviceID != record.Capture.Owner.DeviceID {
			return errors.New("CAPTURE_SOURCE_RETENTION_OWNER_CHANGED")
		}
		ownerClosed := false
		if q.Hold.HoldID != "" {
			var hold contracts.Hold
			if _, err = s.DB.GetInWorkspace(ctx, "hold", q.Hold.HoldID, workspace, &hold); err != nil {
				return err
			}
			if hold.OwnerKind != "run" || hold.OwnerID != q.Hold.OwnerID || hold.DeviceID != prep.DeviceID || hold.HoldID != q.Hold.HoldID {
				return errors.New("CAPTURE_SOURCE_RETENTION_OWNER_CHANGED")
			}
			ownerClosed = hold.State == "released"
		} else {
			var session contracts.NetworkSession
			if _, err = s.DB.GetInWorkspace(ctx, "network_session", record.Capture.SessionID, workspace, &session); err != nil {
				return err
			}
			if session.DeviceID != prep.DeviceID {
				return errors.New("CAPTURE_SOURCE_RETENTION_OWNER_CHANGED")
			}
			ownerClosed = session.State == "ended"
		}
		if record.Capture.State == "closed" && prep.State == "resources_closed" && ownerClosed {
			continue
		}
		found := false
		for _, resource := range prep.Resources {
			if resource.ResourceID != q.ResourceID {
				continue
			}
			if resource.Kind != "android_native_process" || resource.OwnerID != prep.PreparationID || resource.DeviceID != prep.DeviceID {
				return errors.New("CAPTURE_SOURCE_RETENTION_OWNER_CHANGED")
			}
			encoded, err := json.Marshal(resource)
			if err != nil {
				return err
			}
			var value any
			if err = json.Unmarshal(encoded, &value); err != nil {
				return err
			}
			findRefs(value, protected)
			found = true
		}
		if !found {
			return errors.New("CAPTURE_SOURCE_RETENTION_RESOURCE_MISSING")
		}
		if q.ProofRef != "" {
			protected[q.ProofRef] = true
		}
	}
	return nil
}

// Independent source closure can continue after its birth Run was sealed. Its
// exact proofs stay reachable until the source and Session configuration close.
func (s *Store) protectIOSPacketSourceRetirement(ctx context.Context, workspace string, protected map[string]bool) error {
	rows, err := s.DB.List(ctx, "ios_packet_capture", workspace)
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var record struct {
			WorkspaceID string           `json:"workspaceId"`
			Device      contracts.Device `json:"device"`
			Closed      bool             `json:"closed"`
			Plan        struct {
				Owner contracts.NativeNetworkCaptureOwner `json:"Owner"`
			} `json:"plan"`
			SourceRetirement *json.RawMessage `json:"sourceRetirement"`
		}
		if err := contracts.DecodeJSON(raw, &record); err != nil {
			return err
		}
		if record.SourceRetirement == nil {
			continue
		}
		var session contracts.NetworkSession
		if _, err := s.DB.GetInWorkspace(ctx, "network_session", record.Plan.Owner.NetworkSessionID, workspace, &session); err != nil {
			return err
		}
		if record.WorkspaceID != workspace || record.Plan.Owner.DeviceID != record.Device.DeviceID || session.DeviceID != record.Device.DeviceID {
			return errors.New("IOS_PACKET_SOURCE_RETENTION_OWNER_CHANGED")
		}
		if record.Closed && session.State == "ended" {
			continue
		}
		var proof any
		if err := json.Unmarshal(*record.SourceRetirement, &proof); err != nil {
			return err
		}
		findRefs(proof, protected)
	}
	return nil
}

// A sealed Harmony run may still own its interrupted source and private
// cleanup carrier. Keep their exact proofs until the source, Session and hold
// close, then leave them to ordinary history/report retention.
func (s *Store) protectHarmonySourceRetirement(ctx context.Context, workspace string, protected map[string]bool) error {
	rows, err := s.DB.List(ctx, "harmony_capture", workspace)
	if err != nil {
		return err
	}
	for _, raw := range rows {
		var record struct {
			WorkspaceID string                               `json:"workspaceId"`
			Device      contracts.Device                     `json:"device"`
			Closed      bool                                 `json:"closed"`
			Pending     bool                                 `json:"pending"`
			Result      contracts.NativeNetworkCaptureResult `json:"result"`
			Plan        struct {
				Owner contracts.NativeNetworkCaptureOwner `json:"Owner"`
			} `json:"plan"`
			Source *struct {
				Proof        *contracts.CaptureSourceTerminationProof         `json:"proof"`
				Fence        *contracts.NativeNetworkCaptureSourceFenceResult `json:"fence"`
				OSRetirement *struct {
					ProofRef        string `json:"proofRef"`
					FenceRequestID  string `json:"fenceRequestId"`
					FenceDispatched bool   `json:"fenceDispatched"`
				} `json:"osRetirement"`
				RequestID        string                                           `json:"requestId"`
				Input            contracts.NetworkCaptureSourceTerminationRequest `json:"input"`
				SourceResourceID string                                           `json:"sourceResourceId"`
				Hold             *contracts.Hold                                  `json:"hold"`
				ControlCarriers  []struct {
					CarrierID  string `json:"carrierId"`
					ResourceID string `json:"resourceId"`
					ReceiptRef string `json:"receiptRef"`
					State      string `json:"state"`
				} `json:"controlCarriers"`
			} `json:"sourceRetirement"`
		}
		if err := contracts.DecodeJSON(raw, &record); err != nil {
			return err
		}
		if record.Source == nil {
			continue
		}
		q := record.Source
		var session contracts.NetworkSession
		if _, err := s.DB.GetInWorkspace(ctx, "network_session", record.Plan.Owner.NetworkSessionID, workspace, &session); err != nil {
			return err
		}
		if record.WorkspaceID != workspace || q.RequestID == "" || q.Input.PreparationID != record.Plan.Owner.PreparationID ||
			record.Plan.Owner.DeviceID != record.Device.DeviceID || session.DeviceID != record.Device.DeviceID {
			return errors.New("HARMONY_SOURCE_RETENTION_OWNER_CHANGED")
		}
		ownerClosed := true
		if q.Hold != nil {
			var hold contracts.Hold
			if _, err := s.DB.GetInWorkspace(ctx, "hold", q.Hold.HoldID, workspace, &hold); err != nil {
				return err
			}
			if hold.OwnerKind != "run" || hold.OwnerID != q.Hold.OwnerID || hold.DeviceID != record.Device.DeviceID {
				return errors.New("HARMONY_SOURCE_RETENTION_OWNER_CHANGED")
			}
			ownerClosed = hold.State == "released"
		}
		carriersClosed := true
		for _, carrier := range q.ControlCarriers {
			var closure contracts.ResourceClosure
			if _, err := s.DB.GetInWorkspace(ctx, "closure", carrier.ResourceID, workspace, &closure); err != nil {
				return err
			}
			if carrier.ResourceID != carrier.CarrierID+":control" || closure.ResourceID != carrier.ResourceID ||
				closure.Kind != "capture_source_control_carrier" || closure.OwnerScope != "network_session" ||
				closure.OwnerID != session.SessionID || closure.DeviceID != record.Device.DeviceID {
				return errors.New("HARMONY_SOURCE_RETENTION_OWNER_CHANGED")
			}
			carriersClosed = carriersClosed && carrier.State == "closed" && carrier.ReceiptRef != "" && closure.Status == "closed" && closure.ProofRef == carrier.ReceiptRef
		}
		phasesClosed := q.Proof != nil && q.Fence != nil && q.Fence.Operation.State == "completed" && q.Proof.FenceSha256 == q.Fence.FenceSha256 &&
			!record.Pending && record.Result.State == "closed" && record.Result.TunClosed && record.Result.ProducersRetired && record.Result.SystemConsent != nil &&
			record.Result.Operation.RequestID == q.RequestID && record.Result.Operation.Kind == "source_retirement" && record.Result.Operation.State == "completed" &&
			record.Result.AdmissionProof != nil && record.Result.AdmissionProof.SourceTermination != nil && *record.Result.AdmissionProof.SourceTermination == *q.Proof
		if phase := q.OSRetirement; phase != nil {
			phasesClosed = phasesClosed && phase.ProofRef != "" && phase.FenceDispatched && q.Fence != nil && q.Fence.Operation.RequestID == phase.FenceRequestID && q.Proof != nil && q.Proof.TerminationProofRef == phase.ProofRef
		}
		if record.Closed && session.State == "ended" && ownerClosed && carriersClosed && phasesClosed {
			continue
		}
		var value struct {
			Source any `json:"sourceRetirement"`
		}
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		findRefs(value.Source, protected)
		var preparation contracts.PreparationRecord
		if _, err := s.DB.GetInWorkspace(ctx, "preparation", q.Input.PreparationID, workspace, &preparation); err != nil {
			return err
		}
		found := false
		for _, resource := range preparation.Resources {
			if resource.ResourceID != q.SourceResourceID {
				continue
			}
			if resource.Kind != "harmony_native_process" || resource.OwnerID != preparation.PreparationID || resource.DeviceID != record.Device.DeviceID {
				return errors.New("HARMONY_SOURCE_RETENTION_OWNER_CHANGED")
			}
			body, err := json.Marshal(resource)
			if err != nil {
				return err
			}
			var value any
			if err := json.Unmarshal(body, &value); err != nil {
				return err
			}
			findRefs(value, protected)
			found = true
		}
		if !found {
			return errors.New("HARMONY_SOURCE_RETENTION_RESOURCE_MISSING")
		}
	}
	return nil
}
