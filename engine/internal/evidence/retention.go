package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

type limits struct {
	Quota                 int64
	RawDays, RedactedDays int
}

func (s *Store) limits(ctx context.Context, workspace string) (limits, error) {
	l := limits{Quota: 20 << 30, RawDays: 7, RedactedDays: 90}
	var w contracts.Workspace
	if _, e := s.DB.Get(ctx, "workspace", workspace, &w); e != nil {
		if errors.Is(e, store.ErrNotFound) {
			return l, nil
		}
		return l, e
	}
	if value, ok := w.Privacy["maxBytes"].(string); ok {
		n, e := strconv.ParseInt(value, 10, 64)
		if e != nil || n < 1<<20 {
			return l, errors.New("INVALID_EVIDENCE_QUOTA")
		}
		l.Quota = n
	}
	for key, target := range map[string]*int{"rawRetentionDays": &l.RawDays, "redactedRetentionDays": &l.RedactedDays} {
		if value, ok := w.Privacy[key].(float64); ok {
			if value < 1 || value > 3650 || value != float64(int(value)) {
				return l, errors.New("INVALID_EVIDENCE_RETENTION")
			}
			*target = int(value)
		}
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
func (s *Store) protected(ctx context.Context, workspace string) (map[string]bool, error) {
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
	for _, kind := range []string{"baseline", "view_lease"} {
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
				if expiry.Before(time.Now()) {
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
	// A manual traffic snapshot keeps its referenced evidence reachable after
	// the live session advances to another binding. Raw retention still applies.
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
		if !expires.After(time.Now()) {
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
			if item.Sensitive {
				expired, err := time.Parse(time.RFC3339Nano, item.ExpiresAt)
				if err != nil {
					return nil, err
				}
				if !expired.After(time.Now()) {
					continue
				}
			}
			protected[id] = true
		}
	}
	return protected, nil
}
func (s *Store) makeRoom(ctx context.Context, workspace string, needed int64, now time.Time, force bool) error {
	l, e := s.limits(ctx, workspace)
	if e != nil {
		return e
	}
	rows, e := s.DB.List(ctx, "evidence", workspace)
	if e != nil {
		return e
	}
	items := []contracts.EvidenceItem{}
	hashes := map[string]int64{}
	for _, raw := range rows {
		var item contracts.EvidenceItem
		if e = json.Unmarshal(raw, &item); e != nil {
			return e
		}
		if item.Availability != "available" {
			continue
		}
		size, e := strconv.ParseInt(item.Size, 10, 64)
		if e != nil {
			return e
		}
		hashes[item.Hash] = size
		items = append(items, item)
	}
	usage := int64(0)
	for _, size := range hashes {
		usage += size
	}
	protected, e := s.protected(ctx, workspace)
	if e != nil {
		return e
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Sensitive != items[j].Sensitive {
			return items[i].Sensitive
		}
		return items[i].CreatedAt < items[j].CreatedAt
	})
	for _, item := range items {
		expiredAt, e := time.Parse(time.RFC3339Nano, item.ExpiresAt)
		if e != nil {
			return e
		}
		expired := !expiredAt.After(now)
		overQuota := usage+needed > l.Quota
		if protected[item.EvidenceID] || !expired && (!force || !overQuota || !item.Sensitive) {
			continue
		}
		item.Availability = "expired"
		if e = s.DB.Put(ctx, "evidence", item.EvidenceID, workspace, item); e != nil {
			return e
		}
		all, e := s.DB.List(ctx, "evidence", "")
		if e != nil {
			return e
		}
		shared := false
		for _, raw := range all {
			var other contracts.EvidenceItem
			if json.Unmarshal(raw, &other) != nil {
				return errors.New("EVIDENCE_INDEX_CORRUPT")
			}
			if other.Availability == "available" && other.Hash == item.Hash {
				shared = true
				break
			}
		}
		if !shared {
			if e = os.Remove(filepath.Join(s.DB.Root, "objects", item.Hash[:2], item.Hash)); e != nil && !os.IsNotExist(e) {
				return e
			}
		}
		if size, exists := hashes[item.Hash]; exists {
			stillReferenced := false
			for _, raw := range all {
				var other contracts.EvidenceItem
				json.Unmarshal(raw, &other)
				if other.Availability == "available" && other.WorkspaceID == workspace && other.Hash == item.Hash {
					stillReferenced = true
				}
			}
			if !stillReferenced {
				usage -= size
				delete(hashes, item.Hash)
			}
		}
	}
	if needed > 0 && usage+needed > l.Quota {
		return errors.New("EVIDENCE_QUOTA_REQUIRES_ATTENTION")
	}
	return nil
}
