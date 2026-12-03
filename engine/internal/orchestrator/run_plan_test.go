package orchestrator

import (
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

func testSelectionDefinition(frozen []string) workersup.Definition {
	manifest := []workersup.ManifestTest{
		{TestID: "test-a", Title: "A"},
		{TestID: "test-b", Title: "B"},
		{TestID: "test-c", Title: "C"},
	}
	config := map[string]any{}
	if frozen != nil {
		config["run"] = map[string]any{"testIds": frozen}
	}
	return workersup.Definition{
		DefinitionHash: "definition-test-selection",
		WorkspaceID:    "workspace-test-selection",
		Manifest:       manifest,
		Config:         config,
	}
}

func testSelectionRun(testIDs []string) contracts.Run {
	return contracts.Run{
		RunID:           "run-test-selection",
		WorkspaceID:     "workspace-test-selection",
		DefinitionHash:  "definition-test-selection",
		TestIDs:         testIDs,
		CoverageTargets: []contracts.RunCoverageTarget{{Platform: "android", RuntimeKind: "physical"}},
	}
}

func plannedTestIDs(plan RunPlan) []string {
	ids := []string{}
	seen := map[string]bool{}
	for _, cell := range plan.Cells {
		if !seen[cell.TestID] {
			ids = append(ids, cell.TestID)
			seen[cell.TestID] = true
		}
	}
	return ids
}

func TestRunPlanUsesRunTestSelection(t *testing.T) {
	definition := testSelectionDefinition([]string{"test-a", "test-b"})
	plan, err := makeRunPlan(testSelectionRun([]string{"test-b"}), definition)
	if err != nil {
		t.Fatal(err)
	}
	ids := plannedTestIDs(plan)
	if len(ids) != 1 || ids[0] != "test-b" {
		t.Fatalf("planned test IDs = %v, want [test-b]", ids)
	}
}

func TestRunPlanRejectsUnknownRunTestSelection(t *testing.T) {
	definition := testSelectionDefinition([]string{"test-a", "test-b"})
	_, err := makeRunPlan(testSelectionRun([]string{"test-c"}), definition)
	if err == nil || err.Error() != "RUN_TEST_SELECTION_NOT_FOUND" {
		t.Fatalf("makeRunPlan error = %v, want RUN_TEST_SELECTION_NOT_FOUND", err)
	}
}

func TestRunPlanWithoutRunTestSelectionIsUnchanged(t *testing.T) {
	definition := testSelectionDefinition([]string{"test-a", "test-b"})
	plan, err := makeRunPlan(testSelectionRun(nil), definition)
	if err != nil {
		t.Fatal(err)
	}
	ids := plannedTestIDs(plan)
	if len(ids) != 2 || ids[0] != "test-a" || ids[1] != "test-b" {
		t.Fatalf("planned test IDs = %v, want [test-a test-b]", ids)
	}
}
