package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestActEvidenceReferencesFollowOnlyOriginalLiveHold(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	hold := contracts.Hold{HoldID: "held", DeviceID: "device", WorkspaceID: "w", State: "active"}
	record := map[string]any{"inputId": "act", "holdId": "held", "deviceId": "device", "sessionId": "session", "evidenceRefs": []string{"shot", "diff"}}
	for _, d := range []Doc{{Kind: "hold", ID: hold.HoldID, Workspace: "w", Value: hold}, {Kind: "input_act_evidence", ID: "act", Workspace: "w", Value: record}, {Kind: "input_act_evidence", ID: "foreign", Workspace: "other", Value: map[string]any{"holdId": "held", "evidenceRefs": 1}}, {Kind: "input_act_evidence", ID: "history", Workspace: "w", Value: map[string]any{"holdId": "released", "evidenceRefs": 1}}} {
		if err := s.Put(ctx, d.Kind, d.ID, d.Workspace, d.Value); err != nil {
			t.Fatal(err)
		}
	}
	refs, err := s.LiveObservationEvidenceRefs(ctx, "w")
	if err != nil || len(refs) != 2 || refs[0] != "shot" || refs[1] != "diff" {
		t.Fatal(refs, err)
	}
	record["deviceId"] = "foreign"
	if err := s.Put(ctx, "input_act_evidence", "act", "w", record); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LiveObservationEvidenceRefs(ctx, "w"); !errors.Is(err, ErrConflict) {
		t.Fatal("foreign action capture protected", err)
	}
	hold.State = "released"
	if err := s.Put(ctx, "hold", hold.HoldID, "w", hold); err != nil {
		t.Fatal(err)
	}
	refs, err = s.LiveObservationEvidenceRefs(ctx, "w")
	if err != nil || len(refs) != 0 {
		t.Fatal(refs, err)
	}
	plan, err := s.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+liveActEvidenceRefsQuery, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	details := ""
	for plan.Next() {
		var id, parent, unused int
		var detail string
		if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details += detail + "\n"
	}
	if err := plan.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, "SEARCH docs USING INDEX docs_runtime_active") || !strings.Contains(details, "SEARCH a USING INDEX docs_act_evidence_hold") {
		t.Fatal("Act retention scanned historical action payloads", details)
	}
}

func TestReleasedActHoldRetainsCaptureUntilRunReportHandoff(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	run := contracts.Run{RunID: "run", WorkspaceID: "w", DeviceIDs: []string{"device"}}
	hold := contracts.Hold{HoldID: "held", WorkspaceID: "w", OwnerID: "run", OwnerKind: "run", DeviceID: "device", Epoch: "7", State: "released"}
	input := contracts.NativeInput{InputID: "act", OwnerID: "run", HoldID: "held", DeviceID: "device", Epoch: "7", SessionID: "session", Operation: "act"}
	capture := map[string]any{"inputId": "act", "holdId": "held", "deviceId": "device", "sessionId": "session", "evidenceRefs": []string{"ev_shot"}}
	for _, doc := range []Doc{{Kind: "run", ID: "run", Workspace: "w", Value: run}, {Kind: "hold", ID: "held", Workspace: "w", Value: hold}, {Kind: "input", ID: "act", Workspace: "w", Value: input}, {Kind: "input_act_evidence", ID: "act", Workspace: "w", Value: capture}, {Kind: "input_act_evidence", ID: "foreign", Workspace: "other", Value: map[string]any{"holdId": "held", "evidenceRefs": 1}}, {Kind: "input", ID: "history", Workspace: "w", Value: map[string]any{"ownerId": "sealed", "payload": true}}} {
		if err := s.Put(ctx, doc.Kind, doc.ID, doc.Workspace, doc.Value); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	refs, err := s.LiveObservationEvidenceRefs(ctx, "w")
	if err != nil || len(refs) != 1 || refs[0] != "ev_shot" {
		t.Fatal("released hold lost active run evidence", refs, err)
	}
	capture["sessionId"] = "foreign"
	if err := s.Put(ctx, "input_act_evidence", "act", "w", capture); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LiveObservationEvidenceRefs(ctx, "w"); !errors.Is(err, ErrConflict) {
		t.Fatal("cross-session capture admitted", err)
	}
	run.SealedAt = "2026-10-31T00:00:00Z"
	if err := s.Put(ctx, "run", "run", "w", run); err != nil {
		t.Fatal(err)
	}
	refs, err = s.LiveObservationEvidenceRefs(ctx, "w")
	if err != nil || len(refs) != 0 {
		t.Fatal("sealed history permanently protected", refs, err)
	}
	plan, err := s.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+liveRunActEvidenceRefsQuery, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	var details string
	for plan.Next() {
		var id, parent, unused int
		var detail string
		if err := plan.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		details += detail + "\n"
	}
	if err := plan.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, "SEARCH docs USING INDEX docs_runtime_active") || !strings.Contains(details, "SEARCH i USING INDEX docs_input_owner") || strings.Contains(details, "SCAN i") || strings.Contains(details, "SCAN a") {
		t.Fatal("active run Act retention scanned history", details)
	}
}
