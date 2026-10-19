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
	TestID     string `json:"testId"`
	Title      string `json:"title"`
	DeviceID   string `json:"deviceId"`
	Platform   string `json:"platform"`
	Applicable bool   `json:"applicable"`
}

func runPlanHash(plan RunPlan) string {
	plan.Hash = ""
	raw, _ := json.Marshal(plan)
	return workersup.Hash(raw)
}

func makeRunPlan(r contracts.Run, definition workersup.Definition, platforms map[string]string) (RunPlan, error) {
	plan := RunPlan{RunID: r.RunID, WorkspaceID: r.WorkspaceID, DefinitionHash: r.DefinitionHash, Cells: []PlannedCase{}}
	seen := map[string]bool{}
	for _, test := range definition.Manifest {
		if test.TestID == "" || seen[test.TestID] {
			return plan, errors.New("RUN_PLAN_TEST_ID_INVALID")
		}
		seen[test.TestID] = true
		for _, device := range r.DeviceIDs {
			platform := platforms[device]
			if platform == "" {
				return plan, errors.New("RUN_PLAN_DEVICE_PLATFORM_MISSING")
			}
			plan.Cells = append(plan.Cells, PlannedCase{TestID: test.TestID, Title: test.Title, DeviceID: device, Platform: platform, Applicable: len(test.Options.Platforms) == 0 || contains(test.Options.Platforms, platform)})
		}
	}
	plan.Hash = runPlanHash(plan)
	return plan, nil
}

func (o *Orchestrator) planRun(ctx context.Context, r contracts.Run, definition workersup.Definition) (RunPlan, error) {
	platforms := map[string]string{}
	for _, id := range r.DeviceIDs {
		device, err := o.Authority.Device(ctx, id)
		if err != nil {
			return RunPlan{}, err
		}
		platforms[id] = device.Platform
	}
	return makeRunPlan(r, definition, platforms)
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
