package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestObservationReferenceQueryFollowsOnlyRealLiveHold(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	hold := contracts.Hold{HoldID: "held", DeviceID: "device", WorkspaceID: "w", State: "active"}
	observation := contracts.Observation{ObsID: "observation", DeviceID: hold.DeviceID, Origin: contracts.ObservationOrigin{HoldID: hold.HoldID}, TreeRef: "ev_tree", ScreenshotRef: "ev_shot", Projection: "combined"}
	for _, d := range []Doc{
		{Kind: "hold", ID: hold.HoldID, Workspace: "w", Value: hold},
		{Kind: "observation", ID: observation.ObsID, Workspace: "w", Value: observation},
		// Neither foreign nor unattached malformed history may be decoded.
		{Kind: "observation", ID: "foreign", Workspace: "other", Value: map[string]any{"origin": map[string]any{"holdId": hold.HoldID}, "tree": 1}},
		{Kind: "observation", ID: "historical", Workspace: "w", Value: map[string]any{"origin": map[string]any{"holdId": "released"}, "tree": 1}},
	} {
		if err = s.Put(ctx, d.Kind, d.ID, d.Workspace, d.Value); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.LiveObservationEvidenceRefs(ctx, "w")
	if err != nil || len(rows) != 2 || rows[0] != "ev_tree" || rows[1] != "ev_shot" {
		t.Fatal(rows, err)
	}
	observation.DeviceID = "different-device"
	if err = s.Put(ctx, "observation", observation.ObsID, "w", observation); err != nil {
		t.Fatal(err)
	}
	if _, err = s.LiveObservationEvidenceRefs(ctx, "w"); !errors.Is(err, ErrConflict) {
		t.Fatal("foreign device accepted", err)
	}
	hold.State = "released"
	if err = s.Put(ctx, "hold", hold.HoldID, "w", hold); err != nil {
		t.Fatal(err)
	}
	if rows, err = s.LiveObservationEvidenceRefs(ctx, "w"); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}

	plan, err := s.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+liveObservationRefsQuery, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	details := ""
	for plan.Next() {
		var id, parent, unused int
		var detail string
		if err = plan.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details += detail + "\n"
	}
	if err = plan.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, "SEARCH docs USING INDEX docs_runtime_active") || !strings.Contains(details, "SEARCH o USING INDEX docs_observation_hold") {
		t.Fatal("retention scanned observation history", details)
	}
}

func TestObservationAndHoldChangesInvalidateRetentionGuardAtomically(t *testing.T) {
	for _, kind := range []string{"observation", "hold", "input_act_evidence"} {
		t.Run(kind, func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx := context.Background()
			item := indexedItem("item", "w", seedIndexedObject(t, s, "journal", 10), 10)
			if err = s.Put(ctx, "evidence", item.EvidenceID, "w", item); err != nil {
				t.Fatal(err)
			}
			revision, err := s.Get(ctx, "evidence", item.EvidenceID, &item)
			if err != nil {
				t.Fatal(err)
			}
			refs, err := s.EvidenceReferenceRevision(ctx, "w")
			if err != nil {
				t.Fatal(err)
			}
			if err = s.Put(ctx, kind, "owner", "w", map[string]any{"state": "active", "holdId": "hold", "evidenceRefs": []string{item.EvidenceID}}); err != nil {
				t.Fatal(err)
			}
			item.Availability = "expired"
			s.EvidenceState().Gate.Lock()
			err = s.BatchEvidence(ctx, []Doc{{Kind: "evidence", ID: item.EvidenceID, Workspace: "w", Value: item, Expected: &revision}}, "stale.collect", item.EvidenceID, nil, EvidenceGuard{Workspace: "w", ReferenceRevision: &refs})
			s.EvidenceState().Gate.Unlock()
			if !errors.Is(err, ErrConflict) {
				t.Fatal("stale retention guard accepted", err)
			}
			before, err := s.EvidenceReferenceRevision(ctx, "w")
			if err != nil {
				t.Fatal(err)
			}
			missing := int64(1)
			err = s.Batch(ctx, []Doc{{Kind: kind, ID: "rolled-back", Workspace: "w", Value: map[string]any{"holdId": "hold"}}, {Kind: "workspace", ID: "missing", Workspace: "w", Expected: &missing, ReadOnly: true}}, "must.rollback", "owner", nil)
			if !errors.Is(err, ErrConflict) {
				t.Fatal(err)
			}
			after, err := s.EvidenceReferenceRevision(ctx, "w")
			if err != nil || after != before {
				t.Fatal("rolled-back journal advanced guard", before, after, err)
			}
		})
	}
}
