package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"errors"
	"strings"
	"testing"
)

func preciseDraftMock(t *testing.T, id, value string) map[string]any {
	t.Helper()
	var scopes map[string]any
	if err := contracts.DecodeJSON([]byte(`{"search-empty":[{"id":"`+id+`","action":"jsonPatch","direction":"response","jsonPatches":[{"op":"replace","path":"/id","value":`+value+`}],"onError":"failClosed"}]}`), &scopes); err != nil {
		t.Fatal(err)
	}
	return scopes
}

func TestDraftMockMergeRetainsExactSuppliedAndUnmodifiedNumbers(t *testing.T) {
	for _, value := range []string{"9007199254740993", "-9007199254740993", "1e309", "0.123456789012345678901"} {
		t.Run(value, func(t *testing.T) {
			original := preciseDraftMock(t, "original", value)
			proposed := preciseDraftMock(t, "added", value)
			merged, err := mergeDraftMockScopes(original, proposed)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"search-empty": append(original["search-empty"].([]any), proposed["search-empty"].([]any)...)}
			assertSameJSON(t, merged, want)
		})
	}
}

func TestSuppliedDraftMockCannotBeReplacedByRoundedNeighbor(t *testing.T) {
	supplied := preciseDraftMock(t, "search-response", "9007199254740993")
	if err := suppliedMockConflict(supplied, preciseDraftMock(t, "search-response", "9007199254740992")); err == nil || err.Error() != "CASE_PLAN_MOCK_CONFLICT" {
		t.Fatal("distinct exact JSON numbers must conflict", err)
	}
	if err := suppliedMockConflict(supplied, supplied); err != nil {
		t.Fatal(err)
	}
}

func TestContinuedDraftPersistsExactMockNumbersAndPlannerCannotChangeSuppliedRule(t *testing.T) {
	for _, mode := range []string{"keep", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			o, _ := verificationFixture(t)
			original := preciseDraftMock(t, "search-response", "9007199254740993")
			base, err := o.SaveDraft(ctx, "w", "", "Search", generatedMockFlow, "flow", nil, original, nil)
			if err != nil {
				t.Fatal(err)
			}
			caseID := base["caseId"].(string)
			output := plannerOutput(generatedMockFlow, nil)
			if mode == "conflict" {
				output["mockScopes"] = preciseDraftMock(t, "search-response", "9007199254740992")
			}
			gateway, request := localMockPlanner(t, o, output)
			planned, err := o.PlanDraftWithContext(ctx, "w", "Extend this case", nil, original, "", nil, nil, nil, &contracts.CaseDraftBase{CaseID: caseID, Revision: 1}, gateway)
			if mode == "conflict" {
				if err == nil || err.Error() != "CASE_PLAN_MOCK_CONFLICT" {
					t.Fatal("planner replaced explicitly supplied rule", planned, err)
				}
			} else if err != nil {
				t.Fatal(err)
			} else {
				assertSameJSON(t, planned.(map[string]any)["mockScopes"], original)
				if !strings.Contains(request(), "9007199254740993") {
					t.Fatal("planner context lost the exact supplied number")
				}
			}
			var stored map[string]any
			revision, err := o.Store.Get(ctx, "case_draft", caseID, &stored)
			if err != nil || revision != map[string]int64{"keep": 2, "conflict": 1}[mode] {
				t.Fatal(revision, err)
			}
			assertSameJSON(t, stored["mockScopes"], original)
		})
	}
}

func TestExactDraftMockExportsUnchangedButCannotFreezeThroughLossyWorkerJSON(t *testing.T) {
	ctx := context.Background()
	o, _ := flowArchiveFixture(t)
	scopes := preciseDraftMock(t, "search-response", "9007199254740993")
	draft, err := o.SaveDraft(ctx, "export-workspace", "", "Search", generatedMockFlow, "flow", nil, scopes, nil)
	if err != nil {
		t.Fatal(err)
	}
	caseID := draft["caseId"].(string)
	exported, err := o.ExportDraft(ctx, "export-workspace", caseID, 1)
	if err != nil {
		t.Fatal(err)
	}
	var actual map[string]any
	if err = contracts.DecodeJSON(readFlowArchive(t, exported)["mock-scopes.json"], &actual); err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, actual, scopes)
	revision := int64(1)
	_, err = o.Freeze(ctx, "export-workspace", caseID, "", &revision)
	var failure *workersup.CollectionError
	if !errors.As(err, &failure) || failure.Error() != "UNSAFE_JSON_INTEGER" {
		t.Fatal("a real Worker must not publish a different effective Mock", err)
	}
	for _, kind := range []string{"case_version", "definition", "run", "attempt", "network_session"} {
		rows, err := o.Store.List(ctx, kind, "export-workspace")
		if err != nil || len(rows) != 0 {
			t.Fatal("rejected collection published state", kind, len(rows), err)
		}
	}
}
