package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
)

const recordedExplorationSource = `{"case":"shared goal","requires":{},"steps":[{"tap":{"id":"search"}}]}`

// This fixture exercises the real SQLite publication and evidence owners. It
// has no native transport and establishes no device/exploration acceptance.
func explorationProvenanceFixture(t *testing.T, devices ...string) (*Orchestrator, contracts.Run) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p := privacy.New(privacy.NewMemoryKeys())
	e, err := evidence.New(s, p)
	if err != nil {
		t.Fatal(err)
	}
	o := New(s, authority.New(s, e, p, nil), nil, e, nil, nil, p)
	r := contracts.Run{RunID: "explore-provenance", WorkspaceID: "w", Kind: "exploration", DefinitionHash: strings.Repeat("a", 64), DeviceIDs: devices, AttemptIDs: []string{}, Lifecycle: "running", CreatedAt: store.Now()}
	docs := []store.Doc{
		{Kind: "workspace", ID: "w", Workspace: "w", Value: contracts.Workspace{WorkspaceID: "w", Root: t.TempDir()}},
		{Kind: "run", ID: r.RunID, Workspace: "w", Value: r},
		{Kind: "run_native_scope", ID: r.RunID, Workspace: "w", Value: emptyNativeScope(r)},
	}
	for _, device := range devices {
		docs = append(docs, store.Doc{Kind: "device", ID: device, Value: contracts.Device{DeviceID: device, Platform: "android", Kind: "simulator"}})
	}
	if err := s.Batch(ctx, docs, "fixture", r.RunID, nil); err != nil {
		t.Fatal(err)
	}
	return o, r
}

func completedProvenanceAttempt(t *testing.T, o *Orchestrator, r contracts.Run, device string) contracts.Attempt {
	t.Helper()
	ctx := context.Background()
	item, err := o.Evidence.Put(ctx, r.WorkspaceID, "tree", []byte(`{"observed":true}`), false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	a := contracts.Attempt{AttemptID: store.ID("attempt"), RunID: r.RunID, TestID: "exploration", DeviceID: device, DefinitionHash: r.DefinitionHash, Lifecycle: "running", StartedAt: store.Now(), Checks: []contracts.CheckResult{}, Inputs: []contracts.NativeInput{}, Obligations: []contracts.Obligation{}, Cleanup: []contracts.ResourceClosure{}, EvidenceComplete: true, EvidenceRefs: []string{item.EvidenceID}}
	if err := o.Store.Put(ctx, "attempt", a.AttemptID, r.WorkspaceID, a); err != nil {
		t.Fatal(err)
	}
	a.Lifecycle = "completed"
	return a
}

func TestExplorationProvenanceParallelSameTitleKeepsDistinctOrigins(t *testing.T) {
	ctx := context.Background()
	o, r := explorationProvenanceFixture(t, "android-a", "android-b")
	attempts := []contracts.Attempt{completedProvenanceAttempt(t, o, r, "android-a"), completedProvenanceAttempt(t, o, r, "android-b")}
	extra, err := o.Evidence.Put(ctx, "w", "tree", []byte(`{"drained":true}`), false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	if err := o.addAttemptEvidence(ctx, "w", attempts[0].AttemptID, []string{extra.EvidenceID, attempts[0].EvidenceRefs[0]}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make([]contracts.Attempt, len(attempts))
	errs := make([]error, len(attempts))
	for i := range attempts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = o.sealExplorationAttempt(ctx, r, attempts[i], "shared goal", recordedExplorationSource)
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for i, a := range results {
		if errs[i] != nil || a.GeneratedDraft.Revision != 1 || a.GeneratedDraft.CaseID == "" || seen[a.GeneratedDraft.CaseID] || a.Verdict.Headline != "explored" {
			t.Fatal("same-title device attempts lost their own draft", a, errs[i])
		}
		seen[a.GeneratedDraft.CaseID] = true
		var draft contracts.CaseDraft
		if _, err := o.Store.GetInWorkspace(ctx, "case_draft", a.GeneratedDraft.CaseID, "w", &draft); err != nil {
			t.Fatal(err)
		}
		want := contracts.ExplorationOrigin{RunID: r.RunID, AttemptID: a.AttemptID, DeviceID: attempts[i].DeviceID, DefinitionHash: r.DefinitionHash, RecordedRevision: 1, EvidenceRefs: a.EvidenceRefs}
		if draft.Source != recordedExplorationSource || draft.Title != "shared goal · 探索草稿" || !reflect.DeepEqual(draft.ExplorationOrigin, want) {
			t.Fatal("draft linked to the other device's same-title Attempt", draft, want)
		}
		if i == 0 && (len(a.EvidenceRefs) != 2 || !contains(a.EvidenceRefs, extra.EvidenceID)) {
			t.Fatal("finalization discarded committed drained-operation evidence", a.EvidenceRefs)
		}
	}
}

func TestExplorationProvenanceKeepsCommittedAttachmentThroughSealedReport(t *testing.T) {
	ctx := context.Background()
	o, r := explorationProvenanceFixture(t, "android-a")
	a := completedProvenanceAttempt(t, o, r, "android-a")
	const text = "Recorded public search path"
	if _, err := o.artifactAttach(ctx, "w", a, map[string]any{"name": "exploration path", "contentType": "text/plain", "text": text}); err != nil {
		t.Fatal(err)
	}
	// The loop still has its original snapshot while the actual attachment
	// operation has already committed both metadata and evidence ownership.
	if len(a.Attachments) != 0 {
		t.Fatal("fixture did not retain the stale loop snapshot")
	}
	var committed contracts.Attempt
	if _, err := o.Store.Get(ctx, "attempt", a.AttemptID, &committed); err != nil || len(committed.Attachments) != 1 {
		t.Fatal("actual attachment operation did not commit", committed, err)
	}
	attachment := committed.Attachments[0]
	a, err := o.sealExplorationAttempt(ctx, r, a, "shared goal", recordedExplorationSource)
	if err != nil || !reflect.DeepEqual(a.Attachments, committed.Attachments) || !contains(a.EvidenceRefs, attachment.EvidenceID) {
		t.Fatal("sealing erased a committed attachment", a, err)
	}
	var draft contracts.CaseDraft
	if _, err := o.Store.Get(ctx, "case_draft", a.GeneratedDraft.CaseID, &draft); err != nil || !contains(draft.ExplorationOrigin.EvidenceRefs, attachment.EvidenceID) {
		t.Fatal("origin omitted its persisted attachment evidence", draft, err)
	}
	r.AttemptIDs, r.Lifecycle, r.SealedAt, r.Verdict = []string{a.AttemptID}, "finished", store.Now(), a.Verdict
	if err := o.sealReport(ctx, r); err != nil {
		t.Fatal(err)
	}
	report, err := o.Report(ctx, "w", r.RunID)
	if err != nil {
		t.Fatal(err)
	}
	var view struct {
		Attempts         []contracts.Attempt
		EvidenceManifest []contracts.EvidenceItem
	}
	raw, err := json.Marshal(report)
	if err != nil || contracts.DecodeJSON(raw, &view) != nil || len(view.Attempts) != 1 || !reflect.DeepEqual(view.Attempts[0].Attachments, committed.Attachments) || view.Attempts[0].GeneratedDraft != a.GeneratedDraft {
		t.Fatal("sealed report lost attachment metadata or exact source", report, err)
	}
	found := false
	for _, item := range view.EvidenceManifest {
		found = found || item.EvidenceID == attachment.EvidenceID
	}
	data, item, err := evidenceRead(t, o.Evidence, ctx, attachment.EvidenceID, "w", "viewer", false)
	if err != nil || !found || string(data) != text || item.Kind != "author_attachment" || item.Mask != "masked" {
		t.Fatal("sealed attachment became unreadable or left the manifest", item, string(data), found, err)
	}
}

func TestExplorationProvenancePublicationRollsBackEveryWriteBoundary(t *testing.T) {
	for _, scenario := range []struct {
		name, trigger string
		conflict      bool
	}{
		{"draft-write", `CREATE TRIGGER fail_publish BEFORE INSERT ON docs WHEN NEW.kind='case_draft' BEGIN SELECT RAISE(ABORT,'draft unavailable'); END`, false},
		{"attempt-write", `CREATE TRIGGER fail_publish BEFORE UPDATE ON docs WHEN NEW.kind='attempt' BEGIN SELECT RAISE(ABORT,'attempt unavailable'); END`, false},
		{"event-write", `CREATE TRIGGER fail_publish BEFORE INSERT ON events WHEN NEW.kind='exploration.attempt_sealed' BEGIN SELECT RAISE(ABORT,'event unavailable'); END`, false},
		{"attempt-cas", `CREATE TRIGGER fail_publish AFTER INSERT ON docs WHEN NEW.kind='case_draft' BEGIN UPDATE docs SET revision=revision+1 WHERE kind='attempt'; END`, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := context.Background()
			o, r := explorationProvenanceFixture(t, "android-a")
			a := completedProvenanceAttempt(t, o, r, "android-a")
			var before contracts.Attempt
			beforeRevision, err := o.Store.Get(ctx, "attempt", a.AttemptID, &before)
			if err != nil {
				t.Fatal(err)
			}
			beforeSeq, _ := o.Store.Seq(ctx)
			if _, err := o.Store.DB.Exec(scenario.trigger); err != nil {
				t.Fatal(err)
			}
			result, err := o.sealExplorationAttempt(ctx, r, a, "shared goal", recordedExplorationSource)
			if err == nil || scenario.conflict && !errors.Is(err, store.ErrConflict) || result.GeneratedDraft.CaseID != "" || result.Verdict.Headline == "explored" || result.SealedAt != "" {
				t.Fatal("failed publication claimed a generated draft", result, err)
			}
			var after contracts.Attempt
			afterRevision, readErr := o.Store.Get(ctx, "attempt", a.AttemptID, &after)
			if readErr != nil || afterRevision != beforeRevision || !reflect.DeepEqual(after, before) {
				t.Fatal("failed publication changed persisted input/evidence/seal facts", before, after, readErr)
			}
			drafts, readErr := o.Store.List(ctx, "case_draft", "w")
			afterSeq, seqErr := o.Store.Seq(ctx)
			if readErr != nil || len(drafts) != 0 || seqErr != nil || afterSeq != beforeSeq {
				t.Fatal("failed publication left an orphan draft or event", drafts, beforeSeq, afterSeq, readErr, seqErr)
			}
		})
	}
}

func TestExplorationProvenanceRequiresActualEvidenceAndMatchingUnsealedAttempt(t *testing.T) {
	for _, scenario := range []string{"empty-evidence", "wrong-owner", "already-sealed"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			o, r := explorationProvenanceFixture(t, "android-a")
			a := completedProvenanceAttempt(t, o, r, "android-a")
			if scenario == "empty-evidence" {
				a.EvidenceRefs = []string{}
				if err := o.Store.Put(ctx, "attempt", a.AttemptID, "w", a); err != nil {
					t.Fatal(err)
				}
			} else if scenario == "wrong-owner" {
				a.DeviceID = "other"
			} else {
				a.SealedAt = store.Now()
				if err := o.Store.Put(ctx, "attempt", a.AttemptID, "w", a); err != nil {
					t.Fatal(err)
				}
			}
			beforeSeq, _ := o.Store.Seq(ctx)
			result, err := o.sealExplorationAttempt(ctx, r, a, "shared goal", recordedExplorationSource)
			if err == nil || result.GeneratedDraft.CaseID != "" || result.Verdict.Headline == "explored" || result.SealedAt != "" {
				t.Fatal("invalid producing facts published an association", result, err)
			}
			drafts, err := o.Store.List(ctx, "case_draft", "w")
			afterSeq, seqErr := o.Store.Seq(ctx)
			if err != nil || len(drafts) != 0 || seqErr != nil || beforeSeq != afterSeq {
				t.Fatal("validation rejection had publication side effects", drafts, err, seqErr)
			}
		})
	}
}

func TestExplorationProvenanceNeverOverridesIncompleteOrUnknownFacts(t *testing.T) {
	for _, scenario := range []string{"local-evidence-incomplete", "persisted-evidence-incomplete", "unknown-input", "unresolved-cleanup"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			o, r := explorationProvenanceFixture(t, "android-a")
			a := completedProvenanceAttempt(t, o, r, "android-a")
			switch scenario {
			case "local-evidence-incomplete":
				a.EvidenceComplete = false
			case "persisted-evidence-incomplete":
				var current contracts.Attempt
				if _, err := o.Store.Get(ctx, "attempt", a.AttemptID, &current); err != nil {
					t.Fatal(err)
				}
				current.EvidenceComplete = false
				if err := o.Store.Put(ctx, "attempt", a.AttemptID, "w", current); err != nil {
					t.Fatal(err)
				}
			case "unknown-input":
				a.Inputs = []contracts.NativeInput{{InputID: "uncertain", OwnerID: r.RunID, AttemptID: a.AttemptID, DeviceID: a.DeviceID, StudioState: "dispatching", Settlement: "unknown_in_flight"}}
			case "unresolved-cleanup":
				a.Cleanup = []contracts.ResourceClosure{{ResourceID: "unresolved", OwnerScope: "attempt", OwnerID: a.AttemptID, Kind: "attempt_operations", Critical: true, RequiredForVerdict: true, Status: "unresolved"}}
			}
			result, err := o.sealExplorationAttempt(ctx, r, a, "shared goal", recordedExplorationSource)
			if err != nil || result.Verdict.Headline == "explored" || result.Verdict.Headline == "pass" || result.GeneratedDraft.CaseID == "" {
				t.Fatal("recorded path promoted incomplete facts to success", result, err)
			}
			if !reflect.DeepEqual(a.Inputs, result.Inputs) || !reflect.DeepEqual(a.Cleanup, result.Cleanup) {
				t.Fatal("publication changed native settlement or cleanup facts", a, result)
			}
		})
	}
}

func TestExplorationProvenanceUnfinishedAttemptSealsWithoutPublishingDraft(t *testing.T) {
	for _, lifecycle := range []string{"cancelled", "budget_exhausted", "input_failed"} {
		t.Run(lifecycle, func(t *testing.T) {
			ctx := context.Background()
			o, r := explorationProvenanceFixture(t, "android-a")
			a := completedProvenanceAttempt(t, o, r, "android-a")
			a.Lifecycle = lifecycle
			result, err := o.sealExplorationAttempt(ctx, r, a, "shared goal", "")
			if err != nil || result.SealedAt == "" || result.GeneratedDraft.CaseID != "" || result.Verdict.Headline == "explored" || result.Verdict.Headline == "pass" {
				t.Fatal("unfinished exploration published a completed source", result, err)
			}
			drafts, err := o.Store.List(ctx, "case_draft", "w")
			if err != nil || len(drafts) != 0 {
				t.Fatal("unfinished exploration left a draft", drafts, err)
			}
		})
	}
}

func TestExplorationProvenanceEditsKeepHistoricalOriginAndOriginalAttemptRevision(t *testing.T) {
	ctx := context.Background()
	o, r := explorationProvenanceFixture(t, "android-a")
	a := completedProvenanceAttempt(t, o, r, "android-a")
	a, err := o.sealExplorationAttempt(ctx, r, a, "shared goal", recordedExplorationSource)
	if err != nil {
		t.Fatal(err)
	}
	var original contracts.CaseDraft
	if _, err := o.Store.Get(ctx, "case_draft", a.GeneratedDraft.CaseID, &original); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{recordedExplorationSource, `{"case":"changed","requires":{},"steps":[]}`} {
		revision := draftRevision(t, o, "w", a.GeneratedDraft.CaseID)
		metadata := map[string]any{"explorationOrigin": contracts.ExplorationOrigin{RunID: "false replacement"}}
		if _, err := o.saveDraft(ctx, "w", a.GeneratedDraft.CaseID, "edited", source, "flow", nil, nil, revision, metadata); err != nil {
			t.Fatal(err)
		}
		var edited contracts.CaseDraft
		if _, err := o.Store.Get(ctx, "case_draft", a.GeneratedDraft.CaseID, &edited); err != nil || !reflect.DeepEqual(edited.ExplorationOrigin, original.ExplorationOrigin) || edited.Revision <= original.Revision {
			t.Fatal("edit replaced or advanced the historical origin", edited, err)
		}
	}
	var after contracts.Attempt
	if _, err := o.Store.Get(ctx, "attempt", a.AttemptID, &after); err != nil || !reflect.DeepEqual(a, after) || after.GeneratedDraft.Revision != 1 {
		t.Fatal("edit relabeled the original sealed exploration", a, after, err)
	}
	plain, err := o.SaveDraft(ctx, "w", "", "manual copy", original.Source, "flow", nil, nil, nil)
	if err != nil || plain["explorationOrigin"] != nil {
		t.Fatal("manual source copy inherited a false origin", plain, err)
	}
}

func TestExplorationProvenanceReportFailureKeepsCommittedSourceAndAttempt(t *testing.T) {
	ctx := context.Background()
	o, r := explorationProvenanceFixture(t, "android-a")
	a := completedProvenanceAttempt(t, o, r, "android-a")
	a, err := o.sealExplorationAttempt(ctx, r, a, "shared goal", recordedExplorationSource)
	if err != nil {
		t.Fatal(err)
	}
	r.AttemptIDs, r.Lifecycle, r.SealedAt, r.Verdict = []string{a.AttemptID}, "finished", store.Now(), a.Verdict
	if _, err := o.Store.DB.Exec(`CREATE TRIGGER fail_report BEFORE INSERT ON docs WHEN NEW.kind='report' BEGIN SELECT RAISE(ABORT,'report unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err := o.sealReport(ctx, r); err == nil || !strings.Contains(err.Error(), "report unavailable") {
		t.Fatal("report publication did not reach the injected commit failure", err)
	}
	o.reportSealFailed(r)
	var after contracts.Attempt
	if _, err := o.Store.Get(ctx, "attempt", a.AttemptID, &after); err != nil || !reflect.DeepEqual(a, after) {
		t.Fatal("report failure changed an already committed origin Attempt", after, err)
	}
	var draft contracts.CaseDraft
	if _, err := o.Store.Get(ctx, "case_draft", a.GeneratedDraft.CaseID, &draft); err != nil || draft.ExplorationOrigin.AttemptID != a.AttemptID {
		t.Fatal("report failure orphaned the committed source", draft, err)
	}
	var report json.RawMessage
	if _, err := o.Store.Get(ctx, "report", r.RunID, &report); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("failed report was published", string(report), err)
	}
	var finalRun contracts.Run
	if _, err := o.Store.Get(ctx, "run", r.RunID, &finalRun); err != nil || finalRun.SealedAt != "" || finalRun.Verdict.Headline != "undetermined" || finalRun.Lifecycle != "host_interrupted" {
		t.Fatal("report failure claimed a successful sealed run", finalRun, err)
	}
}
