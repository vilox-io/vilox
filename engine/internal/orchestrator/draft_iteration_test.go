package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"strings"
	"testing"
)

const iterationFlowSource = `case: Search
inputs: {expected: string}
requires: {screen: {source: ui, required: true}}
steps:
  - launch
  - tap: {id: search}
  - check: {id: screen, ui: {id: title, text: {equalsFrom: expected}}}
`

func iterationTestDraft(t *testing.T, source string) map[string]any {
	t.Helper()
	return map[string]any{"caseId": "case", "workspaceId": "w", "revision": int64(1), "title": "Search", "sourceKind": "flow", "source": source,
		"draft": true, "updatedAt": store.Now(), "inputs": map[string]string{"expected": "Search"}, "mockScopes": map[string]any{}, "sourceRefs": []string{}, "knowledgeRoots": []string{}}
}

func iterationCandidate(t *testing.T, baseline map[string]any) map[string]any {
	t.Helper()
	candidate, err := iterationObject(baseline)
	if err != nil {
		t.Fatal(err)
	}
	revision, _ := contracts.JSONInteger(baseline["revision"])
	candidate["revision"] = revision + 1
	candidate["baseCase"] = contracts.CaseDraftBase{CaseID: baseline["caseId"].(string), Revision: revision}
	return candidate
}

func savedIteration(t *testing.T, draft map[string]any) map[string]any {
	t.Helper()
	iteration, err := iterationObject(draft["iteration"])
	if err != nil {
		t.Fatal(err)
	}
	if err := validateDraftIteration(draft); err != nil {
		t.Fatal("iteration is detached from saved candidate", err)
	}
	return iteration
}

func hasIterationChange(t *testing.T, iteration map[string]any, category, operation, id string) bool {
	t.Helper()
	for _, raw := range iteration["changes"].([]any) {
		change := raw.(map[string]any)
		if change["category"] == category && change["operation"] == operation && change["id"] == id {
			return true
		}
	}
	return false
}

func TestDraftIterationTracksCompleteCriteriaAndActionContext(t *testing.T) {
	for _, scenario := range []struct {
		name, source, state, category, operation, id string
	}{
		{"format", strings.ReplaceAll(iterationFlowSource, "{id: search}", "{ id: search }"), "unchanged", "", "", ""},
		{"add-check", strings.Replace(iterationFlowSource, "requires: {screen: {source: ui, required: true}}", "requires: {screen: {source: ui, required: true}, hint: ui}", 1) + "  - check: {id: hint, ui: {id: hint}}\n", "additive", "check", "add", "hint"},
		{"input-type", strings.Replace(iterationFlowSource, "expected: string", "expected: number", 1), "review_required", "input_declaration", "modify", "expected"},
		{"remove-input", strings.Replace(iterationFlowSource, "inputs: {expected: string}\n", "", 1), "review_required", "input_declaration", "remove", "expected"},
		{"optional-obligation", strings.Replace(iterationFlowSource, "required: true", "required: false", 1), "review_required", "obligation", "modify", "screen"},
		{"remove-obligation", strings.Replace(iterationFlowSource, "requires: {screen: {source: ui, required: true}}", "requires: {}", 1), "review_required", "obligation", "remove", "screen"},
		{"text-to-visible", strings.Replace(iterationFlowSource, ", text: {equalsFrom: expected}", "", 1), "review_required", "check", "modify", "screen"},
		{"change-selector", strings.Replace(iterationFlowSource, "id: title", "id: other", 1), "review_required", "check", "modify", "screen"},
		{"remove-check", strings.Replace(iterationFlowSource, "  - check: {id: screen, ui: {id: title, text: {equalsFrom: expected}}}\n", "", 1), "review_required", "check", "remove", "screen"},
		{"move-check", strings.Replace(iterationFlowSource, "  - tap: {id: search}\n  - check: {id: screen, ui: {id: title, text: {equalsFrom: expected}}}", "  - check: {id: screen, ui: {id: title, text: {equalsFrom: expected}}}\n  - tap: {id: search}", 1), "review_required", "check_position", "modify", "screen"},
		{"same-action-count-different-target", strings.Replace(iterationFlowSource, "id: search", "id: other", 1), "review_required", "check_position", "modify", "screen"},
		{"new-shared-network-environment", strings.Replace(iterationFlowSource, "steps:", "network: {scope: changed}\nsteps:", 1), "review_required", "check_dependency", "modify", "flow.network"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			baseline := iterationTestDraft(t, iterationFlowSource)
			candidate := iterationCandidate(t, baseline)
			candidate["source"] = scenario.source
			if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
				t.Fatal(err)
			}
			iteration := savedIteration(t, candidate)
			if iteration["state"] != scenario.state {
				t.Fatal(iteration)
			}
			if scenario.category != "" && !hasIterationChange(t, iteration, scenario.category, scenario.operation, scenario.id) {
				t.Fatal("missing exact changed criterion", iteration)
			}
		})
	}
}

func TestDraftIterationDoesNotMistakeCheckInsertionForActionMovement(t *testing.T) {
	baseline := iterationTestDraft(t, iterationFlowSource)
	candidate := iterationCandidate(t, baseline)
	candidate["source"] = strings.Replace(strings.Replace(iterationFlowSource, "required: true}}", "required: true}, hint: ui}", 1), "  - check: {id: screen", "  - check: {id: hint, ui: {id: hint}}\n  - check: {id: screen", 1)
	if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
		t.Fatal(err)
	}
	iteration := savedIteration(t, candidate)
	if iteration["state"] != "additive" || hasIterationChange(t, iteration, "check_position", "modify", "screen") {
		t.Fatal("absolute step indexes caused a false movement", iteration)
	}
	baseline["source"] = iterationFlowSource + "  - check: {id: screen, ui: {id: title}}\n"
	candidate = iterationCandidate(t, baseline)
	candidate["source"] = iterationFlowSource
	if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
		t.Fatal(err)
	}
	iteration = savedIteration(t, candidate)
	if !hasIterationChange(t, iteration, "check", "remove", "screen") {
		t.Fatal("a duplicate obligation occurrence disappeared", iteration)
	}
}

func TestDraftIterationRecomputesManualInputsMockAndUnavailableSource(t *testing.T) {
	baseline := iterationTestDraft(t, iterationFlowSource)
	baseline["mockScopes"] = map[string]any{"scope": []any{map[string]any{"id": "r", "action": "mock", "delayMs": 0, "body": "", "status": 200}}}
	candidate := iterationCandidate(t, baseline)
	if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
		t.Fatal(err)
	}
	initial := savedIteration(t, candidate)
	if initial["state"] != "unchanged" {
		t.Fatal("optional zero Mock values were lost", initial)
	}
	for _, scenario := range []string{"inputs", "mock", "invalid-source", "non-flow"} {
		t.Run(scenario, func(t *testing.T) {
			edited := iterationCandidate(t, candidate)
			delete(edited, "iteration")
			delete(edited, "baseCase") // Manual save's source-change path drops old model context.
			switch scenario {
			case "inputs":
				edited["inputs"] = map[string]string{"expected": "Other"}
			case "mock":
				edited["mockScopes"] = map[string]any{"scope": []any{map[string]any{"id": "r", "action": "mock", "delayMs": 0, "body": "changed", "status": 200}}}
			case "invalid-source":
				edited["source"] = "requires: [\n"
			case "non-flow":
				edited["sourceKind"] = "typescript"
			}
			if err := recomputeDraftIteration(candidate, edited, acceptedCaseBaseline{}); err != nil {
				t.Fatal(err)
			}
			iteration := savedIteration(t, edited)
			want := "review_required"
			if scenario == "invalid-source" || scenario == "non-flow" {
				want = "unavailable"
			}
			if iteration["state"] != want || iteration["baselineHash"] != initial["baselineHash"] || iteration["changesHash"] == initial["changesHash"] || edited["baseCase"] == nil {
				t.Fatal("manual edit discarded or reused stale comparison", iteration)
			}
		})
	}
}

func TestDraftIterationRejectsDetachedHashesAndUnknownCollectionFields(t *testing.T) {
	baseline := iterationTestDraft(t, iterationFlowSource)
	candidate := iterationCandidate(t, baseline)
	if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"source", "baseline", "state", "changes", "revision", "unknown-field"} {
		t.Run(scenario, func(t *testing.T) {
			edited, _ := iterationObject(candidate)
			iteration := edited["iteration"].(map[string]any)
			switch scenario {
			case "source":
				edited["source"] = generatedUIFlow
			case "baseline":
				iteration["baseline"].(map[string]any)["source"] = generatedUIFlow
			case "state":
				iteration["state"] = "review_required"
			case "changes":
				iteration["changes"] = []any{map[string]any{"category": "check", "operation": "remove", "id": "screen"}}
			case "revision":
				edited["revision"] = int64(3)
			case "unknown-field":
				edited["discardedByNarrowProjection"] = true
			}
			if err := validateCollectionDraft(edited); err == nil {
				t.Fatal("invalid complete snapshot accepted", scenario)
			}
		})
	}
}

func TestVerificationSavesChangedCriteriaWithoutDispatchAndAllowsExactExplicitTry(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	baseline, err := o.SaveDraft(ctx, "w", "", "Search", iterationFlowSource, "flow", map[string]string{"expected": "Search"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	caseID := baseline["caseId"].(string)
	revision := baseline["revision"].(int64)
	weakened := strings.Replace(iterationFlowSource, ", text: {equalsFrom: expected}", "", 1)
	gateway, _ := localMockPlanner(t, o, plannerOutput(weakened, nil))
	result, err := o.SubmitVerification(ctx, "w", "Change the old requirement", map[string]any{"screen": "Visibility is now sufficient"}, "", "", []string{"android"}, nil, "", nil, nil, nil, true, nil, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway)
	if err != nil || result["state"] != "review_required" || result["run"] != nil {
		t.Fatal("changed criteria were rejected or silently dispatched", result, err)
	}
	draft := result["draft"].(map[string]any)
	iteration := savedIteration(t, draft)
	if draft["caseId"] != caseID || draft["revision"] != revision+1 || iteration["state"] != "review_required" {
		t.Fatal(draft)
	}
	for _, kind := range []string{"run", "run_plan", "hold", "input", "attempt", "network_session", "case_version"} {
		rows, err := o.Store.List(ctx, kind, "")
		if err != nil || len(rows) != 0 {
			t.Fatal("review candidate acquired execution resources", kind, len(rows), err)
		}
	}
	status, err := o.VerificationStatus(ctx, "w", result["verificationId"].(string))
	if err != nil || status["state"] != "review_required" || status["runId"] != nil {
		t.Fatal(status, err)
	}
	if _, err = o.TryDraft(ctx, "w", caseID, revision, []string{"android"}, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale explicit trial admitted", err)
	}
	exact := draft["revision"].(int64)
	run, err := o.TryDraft(ctx, "w", caseID, exact, []string{"android"}, nil)
	if err != nil {
		t.Fatal("explicit exact trial was permanently forbidden", err)
	}
	waitVerificationRun(t, o, run.RunID) // Collection fixture: no native provider/input.
	// A successful trial is not acceptance. Keep this chain unfrozen while
	// checking that model continuations and manual edits retain its baseline.
	secondFlow := strings.Replace(weakened, "required: true}}", "required: true}, hint: ui}", 1) + "  - check: {id: hint, ui: {id: hint}}\n"
	secondGateway, _ := localMockPlanner(t, o, plannerOutput(secondFlow, nil))
	second, err := o.SubmitVerification(ctx, "w", "Add hint", nil, "", "", []string{"android"}, nil, "", nil, nil, nil, true, nil, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: exact}, secondGateway)
	if err != nil || second["state"] != "review_required" || second["run"] != nil {
		t.Fatal("second model iteration laundered the changed criterion", second, err)
	}
	secondIteration := savedIteration(t, second["draft"].(map[string]any))
	if secondIteration["baselineHash"] != iteration["baselineHash"] || !hasIterationChange(t, secondIteration, "check", "modify", "screen") {
		t.Fatal("second iteration silently adopted the first proposal", secondIteration)
	}
	secondDraft := second["draft"].(map[string]any)
	revision = secondDraft["revision"].(int64)
	manual, err := o.SaveDraft(ctx, "w", caseID, "manual", "requires: [\n", "flow", nil, nil, &revision)
	if err != nil || savedIteration(t, manual)["state"] != "unavailable" {
		t.Fatal("temporarily invalid manual edit lost its baseline", manual, err)
	}
	revision = manual["revision"].(int64)
	restored, err := o.SaveDraft(ctx, "w", caseID, "manual", iterationFlowSource, "flow", map[string]string{"expected": "Search"}, nil, &revision)
	if err != nil {
		t.Fatal(err)
	}
	restoredIteration := savedIteration(t, restored)
	if restoredIteration["state"] != "unchanged" || restoredIteration["baselineHash"] != iteration["baselineHash"] || restored["baseCase"] == nil {
		t.Fatal("manual restoration did not recompute against the real baseline", restored)
	}
	revision = restored["revision"].(int64)
	if _, err = o.Freeze(ctx, "w", caseID, "", &revision); err != nil {
		t.Fatal("explicit new-version publication was forbidden", err)
	}
}

func TestAdditiveVerificationRunsAndAutomaticAdmissionCannotBypassReview(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	baseline, err := o.SaveDraft(ctx, "w", "", "Search", iterationFlowSource, "flow", map[string]string{"expected": "Search"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	caseID, revision := baseline["caseId"].(string), baseline["revision"].(int64)
	added := strings.Replace(iterationFlowSource, "required: true}}", "required: true}, hint: ui}", 1) + "  - check: {id: hint, ui: {id: hint}}\n"
	gateway, _ := localMockPlanner(t, o, plannerOutput(added, nil))
	result, err := o.SubmitVerification(ctx, "w", "Add hint", nil, "", "", []string{"android"}, nil, "", nil, nil, nil, true, nil, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway)
	if err != nil || result["state"] != "running" || result["run"] == nil {
		t.Fatal("additive planning was blocked unnecessarily", result, err)
	}
	run := result["run"].(contracts.Run)
	waitVerificationRun(t, o, run.RunID)
	draft := result["draft"].(map[string]any)
	if savedIteration(t, draft)["state"] != "additive" {
		t.Fatal(draft)
	}
	revision = draft["revision"].(int64)
	modified, err := o.SaveDraft(ctx, "w", caseID, "changed", strings.Replace(added, ", text: {equalsFrom: expected}", "", 1), "flow", nil, nil, &revision)
	if err != nil {
		t.Fatal(err)
	}
	exact := modified["revision"].(int64)
	collected, err := o.collectDraftDefinition(ctx, "w", caseID, exact)
	if err != nil {
		t.Fatal(err)
	}
	request := map[string]any{"verificationId": store.ID("verification"), "workspaceId": "w", "execute": true, "deviceIds": []string{"android"}, "state": "draft", "draft": collected.snapshot}
	if err := o.Store.Put(ctx, "verification_request", request["verificationId"].(string), "w", request); err != nil {
		t.Fatal(err)
	}
	_, err = o.runAdmissionDocuments(ctx, contracts.Run{WorkspaceID: "w", Kind: "draft", DefinitionHash: collected.definition.DefinitionHash, DeviceIDs: []string{"android"}}, runAdmission{request: request, draft: &collected})
	if err == nil || err.Error() != "CASE_ITERATION_REVIEW_REQUIRED" {
		t.Fatal("automatic admission trusted request/UI state over criteria", err)
	}
}

func TestDraftIterationNetworkConditionsAndIndirectParametersRemainVisible(t *testing.T) {
	baseline := iterationTestDraft(t, generatedMockFlow)
	baseline["mockScopes"] = proposedScopes()
	for _, source := range []string{
		strings.Replace(generatedMockFlow, "search-response", "other-rule", 1),
		strings.Replace(generatedMockFlow, "10s", "20s", 1),
		strings.Replace(generatedMockFlow, "within: \"10s\"", "within: \"10s\", sourceStrength: weak", 1),
	} {
		candidate := iterationCandidate(t, baseline)
		candidate["source"] = source
		if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
			t.Fatal(err)
		}
		iteration := savedIteration(t, candidate)
		if iteration["state"] != "review_required" || !hasIterationChange(t, iteration, "check", "modify", "search-hit") {
			t.Fatal("a non-text check condition disappeared", iteration)
		}
	}
}

func TestDraftIterationAddedScopeAlreadySelectedByOldFlowNeedsReview(t *testing.T) {
	baseline := iterationTestDraft(t, generatedMockFlow)
	baseline["mockScopes"] = map[string]any{}
	candidate := iterationCandidate(t, baseline)
	candidate["mockScopes"] = proposedScopes()
	if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
		t.Fatal(err)
	}
	iteration := savedIteration(t, candidate)
	if iteration["state"] != "review_required" || !hasIterationChange(t, iteration, "check_dependency", "modify", "mockScopes.search-empty") {
		t.Fatal("supplying a previously selected scope was treated as independent addition", iteration)
	}
}

func TestDraftIterationDoesNotClaimCrossParserScalarEquivalence(t *testing.T) {
	for _, value := range []string{".inf", "012", "9007199254740992", "2026-10-21", "!custom value"} {
		baseline := iterationTestDraft(t, iterationFlowSource)
		candidate := iterationCandidate(t, baseline)
		candidate["source"] = strings.Replace(iterationFlowSource, "id: search", "id: search, value: "+value, 1)
		if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
			t.Fatal(value, err)
		}
		if iteration := savedIteration(t, candidate); iteration["state"] != "unavailable" {
			t.Fatal("unsupported scalar projection claimed an equivalent comparison", value, iteration)
		}
	}
	baseline := iterationTestDraft(t, strings.Replace(iterationFlowSource, "id: search", "id: search, threshold: 0.5", 1))
	candidate := iterationCandidate(t, baseline)
	candidate["source"] = strings.Replace(baseline["source"].(string), "threshold: 0.5", "threshold: 5e-1", 1)
	if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
		t.Fatal(err)
	}
	if iteration := savedIteration(t, candidate); iteration["state"] != "unchanged" {
		t.Fatal("ordinary finite decimals with the same JS numeric value were blocked", iteration)
	}
	candidate["source"] = strings.Replace(baseline["source"].(string), "threshold: 0.5", "threshold: 0.6", 1)
	if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
		t.Fatal(err)
	}
	if iteration := savedIteration(t, candidate); iteration["state"] != "review_required" {
		t.Fatal("a changed finite decimal disappeared", iteration)
	}
}
