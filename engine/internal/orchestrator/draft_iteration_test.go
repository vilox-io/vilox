package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"strings"
	"testing"
)

func iterationPlan() map[string]any {
	return map[string]any{"options": map[string]any{"requires": map[string]any{"screen": map[string]any{"source": "ui", "required": true}}}, "setup": []any{}, "cleanup": []any{}, "steps": []any{
		map[string]any{"operation": "launch", "params": map[string]any{}},
		map[string]any{"operation": "native.action", "params": map[string]any{"action": "tap", "selector": map[string]any{"id": "search"}}},
		map[string]any{"operation": "check.ui", "params": map[string]any{"obligationId": "screen", "selector": map[string]any{"id": "title"}, "matcher": "text", "expected": "Search"}},
	}}
}

var iterationSource = generatedPlanSource("Search empty result", iterationPlan())

func changedIterationPlan(mutate func(map[string]any)) map[string]any {
	p := iterationPlan()
	mutate(p)
	return p
}
func iterationStep(plan map[string]any, index int) map[string]any {
	return plan["steps"].([]any)[index].(map[string]any)["params"].(map[string]any)
}
func iterationTestDraft(t *testing.T, source string) map[string]any {
	t.Helper()
	return map[string]any{"caseId": "case", "workspaceId": "w", "revision": int64(1), "title": "Search", "sourceKind": "typescript", "source": source, "draft": true, "updatedAt": store.Now(), "mockScopes": map[string]any{}, "documentRefs": []string{}}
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
func requireSourceReview(t *testing.T, iteration map[string]any) {
	t.Helper()
	if iteration["state"] != "unavailable" || iteration["error"] != "CASE_ITERATION_TYPESCRIPT_REVIEW_REQUIRED" || len(iteration["changes"].([]any)) != 0 {
		t.Fatal("changed executable source claimed a proven criterion comparison", iteration)
	}
}

func addedIterationPlan() map[string]any {
	plan := iterationPlan()
	plan["options"].(map[string]any)["requires"].(map[string]any)["hint"] = "ui"
	plan["steps"] = append(plan["steps"].([]any), map[string]any{"operation": "check.ui", "params": map[string]any{"obligationId": "hint", "selector": map[string]any{"id": "hint"}, "matcher": "visible"}})
	return plan
}
func TestDraftIterationTracksCompleteCriteriaAndActionContext(t *testing.T) {
	// Ordinary TypeScript may hide dependencies. Even a visually additive
	// check or formatting edit has no proven semantic comparison.
	moved := iterationPlan()
	steps := moved["steps"].([]any)
	steps[1], steps[2] = steps[2], steps[1]
	removed := iterationPlan()
	removed["steps"] = removed["steps"].([]any)[:2]
	environment := iterationPlan()
	environment["options"].(map[string]any)["network"] = map[string]any{"scope": "changed"}
	scenarios := map[string]string{
		"format":                             strings.Replace(iterationSource, "async context", "async  context", 1),
		"add-check":                          generatedPlanSource("Search empty result", addedIterationPlan()),
		"fixed-value-type":                   "const expected: number = 1;\n" + iterationSource,
		"remove-fixed-expected":              strings.Replace(iterationSource, `"expected":"Search",`, "", 1),
		"optional-obligation":                strings.Replace(iterationSource, `"required":true`, `"required":false`, 1),
		"remove-obligation":                  strings.Replace(iterationSource, `"requires":{"screen":{"required":true,"source":"ui"}}`, `"requires":{}`, 1),
		"text-to-visible":                    strings.Replace(iterationSource, `"matcher":"text"`, `"matcher":"visible"`, 1),
		"change-selector":                    strings.Replace(iterationSource, `"id":"title"`, `"id":"other"`, 1),
		"remove-check":                       generatedPlanSource("Search empty result", removed),
		"move-check":                         generatedPlanSource("Search empty result", moved),
		"same-action-count-different-target": strings.Replace(iterationSource, `"id":"search"`, `"id":"other"`, 1),
		"new-shared-network-environment":     generatedPlanSource("Search empty result", environment),
	}
	for name, source := range scenarios {
		t.Run(name, func(t *testing.T) {
			if source == iterationSource {
				t.Fatal("counterexample did not change source")
			}
			baseline := iterationTestDraft(t, iterationSource)
			candidate := iterationCandidate(t, baseline)
			candidate["source"] = source
			if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
				t.Fatal(err)
			}
			requireSourceReview(t, savedIteration(t, candidate))
			if err := validateAutomaticDraft(candidate); err == nil || err.Error() != "CASE_ITERATION_REVIEW_REQUIRED" {
				t.Fatal("source change bypassed automatic admission", err)
			}
		})
	}
}
func TestDraftIterationDoesNotMistakeCheckInsertionForActionMovement(t *testing.T) {
	duplicate := iterationPlan()
	duplicate["steps"] = append(duplicate["steps"].([]any), duplicate["steps"].([]any)[2])
	for _, pair := range [][2]string{{iterationSource, generatedPlanSource("Search empty result", addedIterationPlan())}, {generatedPlanSource("Search empty result", duplicate), iterationSource}} {
		baseline := iterationTestDraft(t, pair[0])
		candidate := iterationCandidate(t, baseline)
		candidate["source"] = pair[1]
		if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
			t.Fatal(err)
		}
		requireSourceReview(t, savedIteration(t, candidate))
	}
}

func TestDraftIterationRecomputesManualValuesMockAndUnavailableSource(t *testing.T) {
	baseline := iterationTestDraft(t, iterationSource)
	baseline["mockScopes"] = map[string]any{"scope": []any{map[string]any{"id": "r", "action": "mock", "delayMs": 0, "body": "", "status": 200}}}
	candidate := iterationCandidate(t, baseline)
	if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
		t.Fatal(err)
	}
	initial := savedIteration(t, candidate)
	if initial["state"] != "unchanged" {
		t.Fatal("optional zero Mock values were lost", initial)
	}
	for _, scenario := range []string{"fixed-value", "mock", "invalid-source", "legacy-flow"} {
		t.Run(scenario, func(t *testing.T) {
			edited := iterationCandidate(t, candidate)
			delete(edited, "iteration")
			delete(edited, "baseCase")
			switch scenario {
			case "fixed-value":
				edited["source"] = strings.Replace(iterationSource, `"expected":"Search"`, `"expected":"Other"`, 1)
			case "mock":
				edited["mockScopes"] = map[string]any{"scope": []any{map[string]any{"id": "r", "action": "mock", "delayMs": 0, "body": "changed", "status": 200}}}
			case "invalid-source":
				edited["source"] = "import { test } from '@vilox/test'; test("
			case "legacy-flow":
				edited["sourceKind"] = "flow"
			}
			if err := recomputeDraftIteration(candidate, edited, acceptedCaseBaseline{}); err != nil {
				t.Fatal(err)
			}
			if scenario == "legacy-flow" {
				if validateCollectionDraft(edited) == nil {
					t.Fatal("legacy source kind accepted")
				}
				return
			}
			it := savedIteration(t, edited)
			if it["baselineHash"] != initial["baselineHash"] || it["changesHash"] == initial["changesHash"] || edited["baseCase"] == nil {
				t.Fatal("manual edit discarded or reused stale comparison", it)
			}
			if scenario == "mock" {
				if it["state"] != "review_required" || !hasIterationChange(t, it, "check_dependency", "modify", "mockScopes.scope") {
					t.Fatal(it)
				}
			} else {
				requireSourceReview(t, it)
			}
		})
	}
}
func TestDraftIterationRejectsDetachedHashesAndUnknownCollectionFields(t *testing.T) {
	baseline := iterationTestDraft(t, iterationSource)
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
			if validateCollectionDraft(edited) == nil {
				t.Fatal("invalid complete snapshot accepted", scenario)
			}
		})
	}
}

func TestVerificationSavesChangedCriteriaWithoutDispatchAndAllowsExactExplicitTry(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	baseline, err := o.SaveDraft(ctx, "w", "", "Search", iterationSource, "typescript", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	caseID, revision := baseline["caseId"].(string), baseline["revision"].(int64)
	weakenedPlan := changedIterationPlan(func(p map[string]any) { q := iterationStep(p, 2); q["matcher"] = "visible"; delete(q, "expected") })
	gateway, _ := localMockPlanner(t, o, plannerOutput(weakenedPlan, nil))
	result, err := o.SubmitVerification(ctx, "w", "Change the old requirement", map[string]any{"screen": "Visibility is now sufficient"}, "", "", []string{"android"}, "", nil, nil, true, nil, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway, "")
	if err != nil || result["state"] != "review_required" || result["run"] != nil {
		t.Fatal("changed criteria were rejected or silently dispatched", result, err)
	}
	draft := result["draft"].(map[string]any)
	iteration := savedIteration(t, draft)
	requireSourceReview(t, iteration)
	if draft["caseId"] != caseID || draft["revision"] != revision+1 {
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
	if _, err = o.TryDraft(ctx, "w", caseID, revision, []string{"android"}, nil, ""); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale explicit trial admitted", err)
	}
	exact := draft["revision"].(int64)
	run, err := o.TryDraft(ctx, "w", caseID, exact, []string{"android"}, nil, "")
	if err != nil {
		t.Fatal("explicit exact trial was permanently forbidden", err)
	}
	waitVerificationRun(t, o, run.RunID)
	secondPlan, _ := iterationObject(weakenedPlan)
	secondPlan["options"].(map[string]any)["requires"].(map[string]any)["hint"] = "ui"
	secondPlan["steps"] = append(secondPlan["steps"].([]any), map[string]any{"operation": "check.ui", "params": map[string]any{"obligationId": "hint", "selector": map[string]any{"id": "hint"}, "matcher": "visible"}})
	secondGateway, _ := localMockPlanner(t, o, plannerOutput(secondPlan, nil))
	second, err := o.SubmitVerification(ctx, "w", "Add hint", nil, "", "", []string{"android"}, "", nil, nil, true, nil, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: exact}, secondGateway, "")
	if err != nil || second["state"] != "review_required" || second["run"] != nil {
		t.Fatal("second model iteration laundered changed source", second, err)
	}
	secondIteration := savedIteration(t, second["draft"].(map[string]any))
	requireSourceReview(t, secondIteration)
	if secondIteration["baselineHash"] != iteration["baselineHash"] {
		t.Fatal("second iteration silently adopted first proposal", secondIteration)
	}
	secondDraft := second["draft"].(map[string]any)
	revision = secondDraft["revision"].(int64)
	manual, err := o.SaveDraft(ctx, "w", caseID, "manual", "import { test } from '@vilox/test'; test(", "typescript", nil, &revision)
	if err != nil {
		t.Fatal(err)
	}
	requireSourceReview(t, savedIteration(t, manual))
	revision = manual["revision"].(int64)
	restored, err := o.SaveDraft(ctx, "w", caseID, "manual", iterationSource, "typescript", nil, &revision)
	if err != nil {
		t.Fatal(err)
	}
	restoredIteration := savedIteration(t, restored)
	if restoredIteration["state"] != "unchanged" || restoredIteration["baselineHash"] != iteration["baselineHash"] || restored["baseCase"] == nil {
		t.Fatal("restoration did not recompute real baseline", restored)
	}
	revision = restored["revision"].(int64)
	if _, err = o.Freeze(ctx, "w", caseID, "", &revision, ""); err != nil {
		t.Fatal("explicit new-version publication forbidden", err)
	}
}
func TestAddedTypeScriptCheckRequiresReviewAndAutomaticAdmissionCannotBypassIt(t *testing.T) {
	ctx := context.Background()
	o, _ := verificationFixture(t)
	baseline, err := o.SaveDraft(ctx, "w", "", "Search", iterationSource, "typescript", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	caseID, revision := baseline["caseId"].(string), baseline["revision"].(int64)
	added := iterationPlan()
	added["options"].(map[string]any)["requires"].(map[string]any)["hint"] = "ui"
	added["steps"] = append(added["steps"].([]any), map[string]any{"operation": "check.ui", "params": map[string]any{"obligationId": "hint", "selector": map[string]any{"id": "hint"}, "matcher": "visible"}})
	gateway, _ := localMockPlanner(t, o, plannerOutput(added, nil))
	result, err := o.SubmitVerification(ctx, "w", "Add hint", nil, "", "", []string{"android"}, "", nil, nil, true, nil, false, &contracts.CaseDraftBase{CaseID: caseID, Revision: revision}, gateway, "")
	if err != nil || result["state"] != "review_required" || result["run"] != nil {
		t.Fatal("executable addition was implicitly accepted", result, err)
	}
	draft := result["draft"].(map[string]any)
	requireSourceReview(t, savedIteration(t, draft))
	collected, err := o.collectDraftDefinition(ctx, "w", caseID, draft["revision"].(int64), "")
	if err != nil {
		t.Fatal(err)
	}
	request := map[string]any{"verificationId": store.ID("verification"), "workspaceId": "w", "execute": true, "deviceIds": []string{"android"}, "state": "draft", "draft": collected.snapshot}
	if err := o.Store.Put(ctx, "verification_request", request["verificationId"].(string), "w", request); err != nil {
		t.Fatal(err)
	}
	_, err = o.runAdmissionDocuments(ctx, contracts.Run{WorkspaceID: "w", Kind: "draft", DefinitionHash: collected.definition.DefinitionHash, DeviceIDs: []string{"android"}}, runAdmission{request: request, draft: &collected})
	if err == nil || err.Error() != "CASE_ITERATION_REVIEW_REQUIRED" {
		t.Fatal("automatic admission trusted UI state", err)
	}
}
func TestDraftIterationNetworkConditionsAndIndirectParametersRemainVisible(t *testing.T) {
	baseline := iterationTestDraft(t, generatedMockFlow)
	baseline["mockScopes"] = proposedScopes()
	for _, source := range []string{strings.Replace(generatedMockFlow, "search-response", "other-rule", 1), strings.Replace(generatedMockFlow, "10000", "20000", 1), generatedMockFlow + "\nconst sourceStrength = 'weak';\n"} {
		if source == generatedMockFlow {
			t.Fatal("network counterexample unchanged")
		}
		candidate := iterationCandidate(t, baseline)
		candidate["source"] = source
		if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
			t.Fatal(err)
		}
		requireSourceReview(t, savedIteration(t, candidate))
	}
}
func TestDraftIterationAddedScopeAlreadySelectedByExistingSourceNeedsReview(t *testing.T) {
	baseline := iterationTestDraft(t, generatedMockFlow)
	candidate := iterationCandidate(t, baseline)
	candidate["mockScopes"] = proposedScopes()
	if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
		t.Fatal(err)
	}
	it := savedIteration(t, candidate)
	if it["state"] != "review_required" || !hasIterationChange(t, it, "check_dependency", "modify", "mockScopes.search-empty") {
		t.Fatal("selected scope was treated as independent addition", it)
	}
}
func TestDraftIterationDoesNotClaimScalarOrNumericNotationEquivalence(t *testing.T) {
	for _, value := range []string{"Infinity", "012", "9007199254740992", "'2026-10-21'", "unknownValue", "0.5", "5e-1", "'5e-1'"} {
		baseline := iterationTestDraft(t, iterationSource)
		candidate := iterationCandidate(t, baseline)
		candidate["source"] = "const threshold = " + value + ";\n" + iterationSource
		if err := recomputeDraftIteration(baseline, candidate, acceptedCaseBaseline{}); err != nil {
			t.Fatal(value, err)
		}
		requireSourceReview(t, savedIteration(t, candidate))
	}
}
