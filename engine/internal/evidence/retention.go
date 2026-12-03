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
	for _, raw := range runs {
		var run contracts.Run
		if err = json.Unmarshal(raw, &run); err != nil {
			return nil, err
		}
		if run.SealedAt != "" {
			continue
		}
		for _, id := range run.AttemptIDs {
			var attempt any
			if _, err = s.DB.Get(ctx, "attempt", id, &attempt); err != nil {
				return nil, err
			}
			findRefs(attempt, protected)
		}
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
func (s *Store) makeRoom(ctx context.Context, workspace, incomingHash string, needed int64, now time.Time, force bool) error {
	limits, err := s.limits(ctx, workspace)
	if err != nil {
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
	ensureProtected := func() error {
		if protected != nil {
			return nil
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
				if err = s.DB.BatchEvidence(ctx, []store.Doc{{Kind: "evidence", ID: item.EvidenceID, Workspace: workspace, Value: item, Expected: &candidate.Revision}}, "evidence.updated", item.EvidenceID, nil, store.EvidenceGuard{Workspace: workspace, CollectObjects: []string{item.Hash}}); err != nil {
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
