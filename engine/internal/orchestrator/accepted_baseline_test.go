package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func freezeAcceptedDraft(t *testing.T, o *Orchestrator, workspace string, draft map[string]any) contracts.CaseVersion {
	t.Helper()
	revision, _ := contracts.JSONInteger(draft["revision"])
	version, err := o.Freeze(context.Background(), workspace, draft["caseId"].(string), "", &revision)
	if err != nil {
		t.Fatal(err)
	}
	return version
}

func editAcceptedDraft(t *testing.T, o *Orchestrator, workspace string, draft map[string]any, source string) map[string]any {
	t.Helper()
	revision, _ := contracts.JSONInteger(draft["revision"])
	edited, err := o.SaveDraft(context.Background(), workspace, draft["caseId"].(string), "updated", source, "flow", nil, nil, &revision)
	if err != nil {
		t.Fatal(err)
	}
	return edited
}

func TestAcceptedBaselineFreezeRetainsExactAuthorValuesWithRealWorker(t *testing.T) {
	ctx := context.Background()
	o, root := flowArchiveFixture(t)
	if err := os.WriteFile(filepath.Join(root, "vilox.config.ts"), []byte(`export default {mockScopes:{unrelated:[{id:'pass',action:'pass',host:'unrelated.example.test'}]}};`), 0600); err != nil {
		t.Fatal(err)
	}
	scopes := proposedScopes()
	rule := scopes["search-empty"].([]any)[0].(map[string]any)
	rule["delayMs"], rule["grpc"], rule["body"] = 0, false, ""
	inputs := map[string]string{"username": "", "expected": "quoted \"名字\"\nsecond line"}
	draft, err := o.SaveDraft(ctx, "export-workspace", "", "Source values", exportedMockFlow, "flow", inputs, scopes, nil)
	if err != nil {
		t.Fatal(err)
	}
	before, _, revision, err := o.readCollectionDraft(ctx, "export-workspace", draft["caseId"].(string), 1)
	if err != nil {
		t.Fatal(err)
	}
	version := freezeAcceptedDraft(t, o, "export-workspace", draft)
	var baseline map[string]any
	if err := contracts.DecodeJSON(version.SourceDraft, &baseline); err != nil {
		t.Fatal(err)
	}
	want, _ := sourceDraftBaseline(draft)
	assertSameJSON(t, baseline, want)
	if !strings.Contains(string(version.SourceDraft), `"delayMs":0`) || !strings.Contains(string(version.SourceDraft), `"grpc":false`) || !strings.Contains(string(version.SourceDraft), `"body":""`) {
		t.Fatal("RawMessage erased explicit author declarations", string(version.SourceDraft))
	}
	after, _, actual, err := o.readCollectionDraft(ctx, "export-workspace", draft["caseId"].(string), revision)
	if err != nil || actual != revision {
		t.Fatal("Freeze rewrote editable revision", actual, err)
	}
	assertSameJSON(t, before, after)
	var definition workersup.Definition
	if _, err := o.Store.Get(ctx, "definition", version.DefinitionHash, &definition); err != nil {
		t.Fatal(err)
	}
	if definition.Config["mockScopes"].(map[string]any)["unrelated"] == nil || baseline["mockScopes"].(map[string]any)["unrelated"] != nil {
		t.Fatal("accepted source was guessed from merged config", definition.Config, baseline)
	}
	raw, err := os.ReadFile(definition.SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := workersup.VerifySnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	source, _ := base64.StdEncoding.DecodeString(snapshot.Assets["case.flow.yaml"].Base64)
	if string(source) != baseline["source"] {
		t.Fatal("accepted source disagrees with immutable Worker asset")
	}
}

func TestAcceptedBaselineRequiresExplicitFreezeAndPreservesUnacceptedChain(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	original, err := o.SaveDraft(ctx, "w", "", "Search", iterationFlowSource, "flow", map[string]string{"expected": "Search"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	weakened := strings.Replace(iterationFlowSource, ", text: {equalsFrom: expected}", "", 1)
	firstGateway, _ := localMockPlanner(t, o, plannerOutput(weakened, nil))
	planned, err := o.PlanDraftWithContext(ctx, "w", "Change old requirement", nil, nil, "", nil, nil, nil, &contracts.CaseDraftBase{CaseID: original["caseId"].(string), Revision: 1}, firstGateway)
	if err != nil {
		t.Fatal(err)
	}
	r2 := planned.(map[string]any)
	initial := savedIteration(t, r2)
	if initial["state"] != "review_required" {
		t.Fatal(initial)
	}
	// The successful protocol-fixture draft run is not acceptance of its oracle.
	run, err := o.TryDraft(ctx, "w", r2["caseId"].(string), 2, []string{"android"})
	if err != nil {
		t.Fatal(err)
	}
	waitVerificationRun(t, o, run.RunID)
	r3 := editAcceptedDraft(t, o, "w", r2, weakened)
	if it := savedIteration(t, r3); it["baselineHash"] != initial["baselineHash"] || it["state"] != "review_required" || it["baselineVersion"] != nil {
		t.Fatal("unaccepted manual save or draft run laundered criteria", it)
	}
	freezeAcceptedDraft(t, o, "w", r3)
	// The already saved r3 diff remains its original comparison after acceptance.
	_, saved, _, err := o.readCollectionDraft(ctx, "w", r3["caseId"].(string), 3)
	if err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, saved["iteration"], r3["iteration"])
	secondGateway, _ := localMockPlanner(t, o, plannerOutput(weakened, nil))
	next, err := o.PlanDraftWithContext(ctx, "w", "Continue accepted requirement", nil, nil, "", nil, nil, nil, &contracts.CaseDraftBase{CaseID: r3["caseId"].(string), Revision: 3}, secondGateway)
	if err != nil {
		t.Fatal(err)
	}
	r4 := next.(map[string]any)
	it := savedIteration(t, r4)
	assertSameJSON(t, it["baseline"], mustSourceDraft(t, r3))
	if it["state"] != "unchanged" || !sameVerificationSnapshot(it["baselineVersion"], 1) {
		t.Fatal("explicitly accepted change kept requiring old review", it)
	}
	r5 := editAcceptedDraft(t, o, "w", r4, strings.Replace(weakened, "id: title", "id: another", 1))
	thirdGateway, _ := localMockPlanner(t, o, plannerOutput(r5["source"].(string), nil))
	third, err := o.PlanDraftWithContext(ctx, "w", "Continue unaccepted change", nil, nil, "", nil, nil, nil, &contracts.CaseDraftBase{CaseID: r5["caseId"].(string), Revision: 5}, thirdGateway)
	if err != nil {
		t.Fatal(err)
	}
	r6 := third.(map[string]any)
	if it := savedIteration(t, r6); it["state"] != "review_required" || !sameVerificationSnapshot(it["baselineVersion"], 1) || !sameVerificationSnapshot(it["baseline"], mustSourceDraft(t, r3)) {
		t.Fatal("manual and AI continuation replaced accepted baseline", it)
	}
	v2 := freezeAcceptedDraft(t, o, "w", r6)
	r7 := editAcceptedDraft(t, o, "w", r6, r6["source"].(string))
	if it := savedIteration(t, r7); it["state"] != "unchanged" || !sameVerificationSnapshot(it["baselineVersion"], v2.Version) || !sameVerificationSnapshot(it["baseline"], mustSourceDraft(t, r6)) {
		t.Fatal("latest explicit acceptance was ignored", it)
	}
	assertSameJSON(t, r7["baseCase"], contracts.CaseDraftBase{CaseID: r6["caseId"].(string), Revision: 6})
}

func mustSourceDraft(t *testing.T, draft map[string]any) map[string]any {
	t.Helper()
	baseline, err := sourceDraftBaseline(draft)
	if err != nil {
		t.Fatal(err)
	}
	return baseline
}

func TestAcceptedBaselineFreezeDuringPlanningUsesFinalLockedSave(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	o, _ := verificationFixture(t)
	draft, err := o.SaveDraft(ctx, "w", "", "Search", iterationFlowSource, "flow", map[string]string{"expected": "Search"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce, releaseOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enteredOnce.Do(func() { close(entered) })
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		content, _ := json.Marshal(plannerOutput(iterationFlowSource, nil))
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(content)}}}})
	}))
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(release) })
		server.Close()
	})
	gateway := model.New(o.Store, o.Privacy, o.Evidence)
	if _, err := gateway.Configure(ctx, "w", map[string]any{"role": "planner", "provider": "local", "endpoint": server.URL, "model": "accepted-baseline-fixture", "budget": map[string]any{"maxSteps": 2, "maxTokens": 200000, "maxWallMs": 10000, "maxOutputTokens": 4096}}); err != nil {
		t.Fatal(err)
	}
	type result struct {
		draft any
		err   error
	}
	finished := make(chan result, 1)
	go func() {
		d, e := o.PlanDraftWithContext(ctx, "w", "Continue", nil, nil, "", nil, nil, nil, &contracts.CaseDraftBase{CaseID: draft["caseId"].(string), Revision: 1}, gateway)
		finished <- result{d, e}
	}()
	select {
	case <-entered:
	case got := <-finished:
		t.Fatal("planner returned before issuing request", got.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	freezeAcceptedDraft(t, o, "w", draft)
	releaseOnce.Do(func() { close(release) })
	var got result
	select {
	case got = <-finished:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	if it := savedIteration(t, got.draft.(map[string]any)); !sameVerificationSnapshot(it["baselineVersion"], 1) || it["state"] != "unchanged" {
		t.Fatal("planner used stale pre-acceptance baseline", it)
	}
}

func TestAcceptedBaselineFreezeCASPublishesNeitherHalfOnConflict(t *testing.T) {
	ctx := context.Background()
	o, caseID := verificationFixture(t)
	var before map[string]any
	if _, err := o.Store.Get(ctx, "case_draft", caseID, &before); err != nil {
		t.Fatal(err)
	}
	// A real SQLite trigger changes the reviewed draft after version insertion,
	// before the same transaction evaluates its read-only CAS guard.
	if _, err := o.Store.DB.Exec(`CREATE TRIGGER accepted_baseline_conflict AFTER INSERT ON docs WHEN NEW.kind='case_version' BEGIN UPDATE docs SET revision=revision+1,body=json_set(body,'$.revision',revision+1) WHERE kind='case_draft'; END`); err != nil {
		t.Fatal(err)
	}
	revision := int64(1)
	if _, err := o.Freeze(ctx, "w", caseID, "", &revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("freeze ignored changed reviewed revision", err)
	}
	var after map[string]any
	actual, err := o.Store.Get(ctx, "case_draft", caseID, &after)
	if err != nil || actual != 1 {
		t.Fatal(actual, err)
	}
	assertSameJSON(t, before, after)
	versions, err := o.Store.List(ctx, "case_version", "w")
	if err != nil || len(versions) != 0 {
		t.Fatal("failed Freeze left an accepted version", versions, err)
	}
}

func TestAcceptedBaselineReferenceCorruptionBlocksReadsAndSaves(t *testing.T) {
	for _, mutation := range []string{"missing", "workspace", "case", "version", "draft", "kind", "source", "unknown", "mutable-row"} {
		t.Run(mutation, func(t *testing.T) {
			ctx := context.Background()
			o, _ := verificationFixture(t)
			draft, err := o.SaveDraft(ctx, "w", "", "Search", iterationFlowSource, "flow", map[string]string{"expected": "Search"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			freezeAcceptedDraft(t, o, "w", draft)
			candidate := editAcceptedDraft(t, o, "w", draft, iterationFlowSource)
			versionID := draft["caseId"].(string) + ":1"
			var version map[string]any
			if _, err := o.Store.Get(ctx, "case_version", versionID, &version); err != nil {
				t.Fatal(err)
			}
			switch mutation {
			case "missing":
				_, err = o.Store.DB.Exec("DELETE FROM docs WHERE kind='case_version' AND id=?", versionID)
			case "mutable-row":
				err = o.Store.Put(ctx, "case_version", versionID, "w", version)
			default:
				switch mutation {
				case "workspace":
					version["workspaceId"] = "elsewhere"
				case "case":
					version["caseId"] = "foreign"
				case "version":
					version["version"] = 2
				case "draft":
					version["draft"] = true
				case "kind":
					version["sourceKind"] = "typescript"
				case "source":
					version["sourceDraft"].(map[string]any)["source"] = generatedUIFlow
				case "unknown":
					version["ignoredByProjection"] = true
				}
				body, _ := json.Marshal(version)
				_, err = o.Store.DB.Exec("UPDATE docs SET body=? WHERE kind='case_version' AND id=?", body, versionID)
			}
			if err != nil {
				t.Fatal(err)
			}
			o.Workers = nil // Rejected metadata must not dispatch collection.
			if _, _, _, err := o.readCollectionDraft(ctx, "w", draft["caseId"].(string), 2); err == nil {
				t.Fatal("damaged accepted source read as valid", mutation)
			}
			revision := int64(2)
			if _, err := o.SaveDraft(ctx, "w", draft["caseId"].(string), "bad", iterationFlowSource, "flow", nil, nil, &revision); err == nil {
				t.Fatal("save laundered damaged accepted reference", mutation, candidate)
			}
		})
	}
}

func TestAcceptedBaselineRejectsConflictingSameRevisionSources(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	draft, err := o.SaveDraft(ctx, "w", "", "Search", iterationFlowSource, "flow", map[string]string{"expected": "Search"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	version := freezeAcceptedDraft(t, o, "w", draft)
	var conflicting map[string]any
	if _, err := o.Store.Get(ctx, "case_version", fmt.Sprintf("%s:1", version.CaseID), &conflicting); err != nil {
		t.Fatal(err)
	}
	conflicting["version"] = 2
	conflicting["sourceDraft"].(map[string]any)["source"] = generatedUIFlow
	if err := o.Store.Batch(ctx, []store.Doc{{Kind: "case_version", ID: version.CaseID + ":2", Workspace: "w", Value: conflicting, CreateOnly: true}}, "fixture", version.CaseID, nil); err != nil {
		t.Fatal(err)
	}
	revision := int64(1)
	if _, err := o.SaveDraft(ctx, "w", version.CaseID, "bad", iterationFlowSource, "flow", nil, nil, &revision); err == nil || err.Error() != "CASE_ACCEPTED_BASELINE_CONFLICT" {
		t.Fatal("save chose a convenient conflicting version", err)
	}
	if _, err := o.Freeze(ctx, "w", version.CaseID, "", &revision); err == nil || err.Error() != "CASE_ACCEPTED_BASELINE_CONFLICT" {
		t.Fatal("freeze ignored contradictory accepted author source", err)
	}
}

func TestAcceptedBaselineDoesNotInventSourceForStandaloneOrTypeScript(t *testing.T) {
	ctx := context.Background()
	o, root := flowArchiveFixture(t)
	source, err := o.Workers.ExportFlow(ctx, generatedUIFlow, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "case.vilox.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	definition, err := o.Collect(ctx, "export-workspace", []string{"case.vilox.ts"}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := o.SaveDraft(ctx, "export-workspace", "", "TS", "case.vilox.ts", "typescript", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	revision := int64(1)
	ts, err := o.Freeze(ctx, "export-workspace", draft["caseId"].(string), definition.DefinitionHash, &revision)
	if err != nil || len(ts.SourceDraft) != 0 {
		t.Fatal("invented TS Flow source", ts, err)
	}
	standalone, err := o.Freeze(ctx, "export-workspace", "", definition.DefinitionHash, nil)
	if err != nil || len(standalone.SourceDraft) != 0 {
		t.Fatal("invented standalone draft source", standalone, err)
	}
	flow := editAcceptedDraft(t, o, "export-workspace", draft, generatedUIFlow)
	if flow["iteration"] != nil {
		t.Fatal("TS version became an inferred Flow baseline", flow)
	}
}

func TestAcceptedBaselinePreservesExplorationReportAndOriginalRevision(t *testing.T) {
	ctx := context.Background()
	o, run := explorationProvenanceFixture(t, "android-a")
	workerFixture, _ := verificationFixture(t)
	o.Workers = &workersup.Supervisor{Store: o.Store, Node: workerFixture.Workers.Node, Bootstrap: workerFixture.Workers.Bootstrap}
	a := completedProvenanceAttempt(t, o, run, "android-a")
	a, err := o.sealExplorationAttempt(ctx, run, a, "Search", recordedExplorationSource)
	if err != nil {
		t.Fatal(err)
	}
	run.AttemptIDs, run.Lifecycle, run.SealedAt, run.Verdict = []string{a.AttemptID}, "finished", store.Now(), a.Verdict
	if err := o.sealReport(ctx, run); err != nil {
		t.Fatal(err)
	}
	before, err := o.Report(ctx, "w", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	_, draft, _, err := o.readCollectionDraft(ctx, "w", a.GeneratedDraft.CaseID, 1)
	if err != nil {
		t.Fatal(err)
	}
	freezeAcceptedDraft(t, o, "w", draft)
	edited := editAcceptedDraft(t, o, "w", draft, recordedExplorationSource)
	freezeAcceptedDraft(t, o, "w", edited)
	assertSameJSON(t, edited["explorationOrigin"], draft["explorationOrigin"])
	if _, _, _, err := o.readCollectionDraft(ctx, "w", a.GeneratedDraft.CaseID, a.GeneratedDraft.Revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("historical report reference silently opened latest draft", err)
	}
	after, err := o.Report(ctx, "w", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, after, before)
	var saved contracts.Attempt
	if _, err := o.Store.Get(ctx, "attempt", a.AttemptID, &saved); err != nil || saved.GeneratedDraft != a.GeneratedDraft || saved.GeneratedDraft.Revision != 1 {
		t.Fatal("freeze rewrote producing Attempt", saved.GeneratedDraft, err)
	}
}
