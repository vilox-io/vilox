package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
)

// A run's expected work is fixed before it takes any device owner. Results are
// reduced against this set, including cells which never started an attempt.
type RunPlan struct {
	RunID          string        `json:"runId"`
	WorkspaceID    string        `json:"workspaceId"`
	DefinitionHash string        `json:"definitionHash"`
	Cells          []PlannedCase `json:"cells"`
	Hash           string        `json:"hash"`
}

type PlannedCase struct {
	TestID      string `json:"testId"`
	Title       string `json:"title"`
	DeviceID    string `json:"deviceId"`
	Platform    string `json:"platform"`
	RuntimeKind string `json:"runtimeKind"`
	Applicable  bool   `json:"applicable"`
}

func runPlanHash(plan RunPlan) string {
	plan.Hash = ""
	raw, _ := json.Marshal(plan)
	return workersup.Hash(raw)
}

// Selection is part of the frozen run policy. Keep the original author bundle,
// test IDs and assertions; only the immutable expected work is narrowed.
func selectedTests(definition workersup.Definition) ([]workersup.ManifestTest, error) {
	rawRun, exists := definition.Config["run"]
	if !exists {
		return definition.Manifest, nil
	}
	run, ok := rawRun.(map[string]any)
	if !ok {
		return nil, errors.New("INVALID_PROJECT_RUN_POLICY")
	}
	raw, selected := run["testIds"]
	if !selected {
		return definition.Manifest, nil
	}
	bytes, err := json.Marshal(raw)
	var ids []string
	if err != nil || json.Unmarshal(bytes, &ids) != nil || len(ids) == 0 {
		return nil, errors.New("INVALID_RUN_TEST_SELECTION")
	}
	wanted := map[string]bool{}
	for _, id := range ids {
		if id == "" || wanted[id] {
			return nil, errors.New("INVALID_RUN_TEST_SELECTION")
		}
		wanted[id] = true
	}
	result := []workersup.ManifestTest{}
	for _, test := range definition.Manifest {
		if wanted[test.TestID] {
			result = append(result, test)
			delete(wanted, test.TestID)
		}
	}
	if len(wanted) != 0 {
		return nil, errors.New("RUN_TEST_SELECTION_NOT_FOUND")
	}
	return result, nil
}

func makeRunPlan(r contracts.Run, definition workersup.Definition, targets map[string]contracts.Device) (RunPlan, error) {
	plan := RunPlan{RunID: r.RunID, WorkspaceID: r.WorkspaceID, DefinitionHash: r.DefinitionHash, Cells: []PlannedCase{}}
	seen := map[string]bool{}
	for _, test := range definition.Manifest {
		if test.TestID == "" || seen[test.TestID] {
			return plan, errors.New("RUN_PLAN_TEST_ID_INVALID")
		}
		seen[test.TestID] = true
	}
	tests, err := selectedTests(definition)
	if err != nil {
		return plan, err
	}
	for _, test := range tests {
		for _, device := range r.DeviceIDs {
			target := targets[device]
			platform := target.Platform
			if platform == "" {
				return plan, errors.New("RUN_PLAN_DEVICE_PLATFORM_MISSING")
			}
			plan.Cells = append(plan.Cells, PlannedCase{TestID: test.TestID, Title: test.Title, DeviceID: device, Platform: platform, RuntimeKind: target.Kind, Applicable: testApplies(test, target)})
		}
	}
	plan.Hash = runPlanHash(plan)
	return plan, nil
}

func (o *Orchestrator) planRun(ctx context.Context, r contracts.Run, definition workersup.Definition) (RunPlan, error) {
	targets := map[string]contracts.Device{}
	for _, id := range r.DeviceIDs {
		device, err := o.Authority.Device(ctx, id)
		if err != nil {
			return RunPlan{}, err
		}
		targets[id] = device
	}
	return makeRunPlan(r, definition, targets)
}

func (o *Orchestrator) runPlan(ctx context.Context, r contracts.Run) (RunPlan, error) {
	var plan RunPlan
	if _, err := o.Store.Get(ctx, "run_plan", r.RunID, &plan); err != nil {
		return plan, err
	}
	if plan.RunID != r.RunID || plan.WorkspaceID != r.WorkspaceID || plan.DefinitionHash != r.DefinitionHash || plan.Hash != runPlanHash(plan) {
		return plan, errors.New("RUN_PLAN_IDENTITY_MISMATCH")
	}
	return plan, nil
}

func testApplies(test workersup.ManifestTest, device contracts.Device) bool {
	return (len(test.Options.Platforms) == 0 || contains(test.Options.Platforms, device.Platform)) && (len(test.Options.RuntimeKinds) == 0 || contains(test.Options.RuntimeKinds, device.Kind))
}
