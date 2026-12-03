package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"reflect"
)

// A run's expected work is fixed before it takes any device owner. Results are
// reduced against this set, including cells which never started an attempt.
type RunPlan struct {
	RunID           string                        `json:"runId"`
	WorkspaceID     string                        `json:"workspaceId"`
	DefinitionHash  string                        `json:"definitionHash"`
	CoverageTargets []contracts.RunCoverageTarget `json:"coverageTargets"`
	Cells           []PlannedCase                 `json:"cells"`
	Hash            string                        `json:"hash"`
}

type PlannedCase struct {
	CellID           string `json:"cellId"`
	TestID           string `json:"testId"`
	Title            string `json:"title"`
	Platform         string `json:"platform"`
	RuntimeKind      string `json:"runtimeKind"`
	RequiredDeviceID string `json:"requiredDeviceId,omitempty"`
	Applicable       bool   `json:"applicable"`
	// Frozen once from the definition. Admission resolves a Session from it;
	// an attempt never re-derives the need.
	NetworkRequired bool `json:"networkRequired,omitempty"`
}

func runPlanHash(plan RunPlan) string {
	plan.Hash = ""
	raw, _ := json.Marshal(plan)
	return workersup.Hash(raw)
}

// Selection is part of the frozen run policy. Keep the original author bundle,
// test IDs and assertions; only the immutable expected work is narrowed.
func selectedTests(definition workersup.Definition, runTestIDs []string) ([]workersup.ManifestTest, error) {
	rawRun, exists := definition.Config["run"]
	frozen := definition.Manifest
	if exists {
		run, ok := rawRun.(map[string]any)
		if !ok {
			return nil, errors.New("INVALID_PROJECT_RUN_POLICY")
		}
		if raw, selected := run["testIds"]; selected {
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
			frozen = []workersup.ManifestTest{}
			for _, test := range definition.Manifest {
				if wanted[test.TestID] {
					frozen = append(frozen, test)
					delete(wanted, test.TestID)
				}
			}
			if len(wanted) != 0 {
				return nil, errors.New("RUN_TEST_SELECTION_NOT_FOUND")
			}
		}
	}
	if len(runTestIDs) == 0 {
		return frozen, nil
	}
	wanted := map[string]bool{}
	for _, id := range runTestIDs {
		wanted[id] = true
	}
	result := []workersup.ManifestTest{}
	for _, test := range frozen {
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

func runCellID(test string, target contracts.RunCoverageTarget) string {
	var pin any
	if target.RequiredDeviceID != "" {
		pin = target.RequiredDeviceID
	}
	raw, _ := json.Marshal([]any{test, target.Platform, target.RuntimeKind, pin})
	return "cell_" + workersup.Hash(raw)
}

func validateCoverageTargets(targets []contracts.RunCoverageTarget) error {
	if len(targets) == 0 {
		return errors.New("RUN_COVERAGE_TARGETS_REQUIRED")
	}
	seen := map[string]bool{}
	for _, target := range targets {
		if err := contracts.Validate("RunCoverageTarget", target); err != nil {
			return err
		}
		key := target.Platform + "/" + target.RuntimeKind + "/" + target.RequiredDeviceID
		if seen[key] {
			return errors.New("RUN_COVERAGE_TARGET_DUPLICATE")
		}
		seen[key] = true
	}
	return nil
}

func makeRunPlan(r contracts.Run, definition workersup.Definition) (RunPlan, error) {
	plan := RunPlan{RunID: r.RunID, WorkspaceID: r.WorkspaceID, DefinitionHash: r.DefinitionHash, CoverageTargets: append([]contracts.RunCoverageTarget{}, r.CoverageTargets...), Cells: []PlannedCase{}}
	if err := validateCoverageTargets(plan.CoverageTargets); err != nil {
		return plan, err
	}
	seen := map[string]bool{}
	for _, test := range definition.Manifest {
		if test.TestID == "" || seen[test.TestID] {
			return plan, errors.New("RUN_PLAN_TEST_ID_INVALID")
		}
		seen[test.TestID] = true
	}
	tests, err := selectedTests(definition, r.TestIDs)
	if err != nil {
		return plan, err
	}
	for _, test := range tests {
		networkRequired, networkKnown := false, false
		for _, target := range plan.CoverageTargets {
			applicable := testApplies(test, contracts.Device{Platform: target.Platform, Kind: target.RuntimeKind})
			if applicable && !networkKnown {
				environment, err := frozenNetworkEnvironment(definition, test)
				if err != nil {
					return plan, err
				}
				networkRequired, networkKnown = caseRequiresNetworkBinding(test, environment), true
			}
			plan.Cells = append(plan.Cells, PlannedCase{CellID: runCellID(test.TestID, target), TestID: test.TestID, Title: test.Title, Platform: target.Platform, RuntimeKind: target.RuntimeKind, RequiredDeviceID: target.RequiredDeviceID, Applicable: applicable, NetworkRequired: applicable && networkRequired})
		}
	}
	plan.Hash = runPlanHash(plan)
	return plan, nil
}

// Internal draft/qualification/verification entries freeze the already selected
// device targets. External run.start always supplies its coverage explicitly.
func (o *Orchestrator) selectedCoverageTargets(ctx context.Context, devices []string, pinned bool) ([]contracts.RunCoverageTarget, error) {
	targets := []contracts.RunCoverageTarget{}
	seen := map[string]bool{}
	for _, id := range devices {
		device, err := o.Authority.Device(ctx, id)
		if err != nil {
			return nil, err
		}
		target := contracts.RunCoverageTarget{Platform: device.Platform, RuntimeKind: device.Kind}
		if pinned {
			target.RequiredDeviceID = id
		}
		key := target.Platform + "/" + target.RuntimeKind + "/" + target.RequiredDeviceID
		if !seen[key] {
			targets = append(targets, target)
			seen[key] = true
		}
	}
	return targets, validateCoverageTargets(targets)
}

func initialRunAssignments(plan RunPlan, devices []string, targets map[string]contracts.Device) ([]contracts.RunCellAssignment, error) {
	pools := map[string][]string{}
	for _, target := range plan.CoverageTargets {
		key := target.Platform + "/" + target.RuntimeKind + "/" + target.RequiredDeviceID
		for _, id := range devices {
			device := targets[id]
			if device.Platform == target.Platform && device.Kind == target.RuntimeKind && (target.RequiredDeviceID == "" || target.RequiredDeviceID == id) {
				pools[key] = append(pools[key], id)
			}
		}
	}
	for _, id := range devices {
		matched := false
		for _, pool := range pools {
			if contains(pool, id) {
				matched = true
				break
			}
		}
		if !matched {
			return nil, errors.New("RUN_ASSIGNMENT_TARGET_MISMATCH")
		}
	}
	next := map[string]int{}
	assignments := []contracts.RunCellAssignment{}
	for _, cell := range plan.Cells {
		entry := contracts.RunCellAssignment{CellID: cell.CellID, State: "pending", AttemptIDs: []string{}}
		if !cell.Applicable {
			entry.State = "not_run"
			entry.Reason = "platform_not_applicable"
		} else {
			key := cell.Platform + "/" + cell.RuntimeKind + "/" + cell.RequiredDeviceID
			pool := pools[key]
			if len(pool) > 0 {
				entry.DeviceID = pool[next[key]%len(pool)]
				next[key]++
			}
		}
		assignments = append(assignments, entry)
	}
	return assignments, nil
}

func (o *Orchestrator) runPlan(ctx context.Context, r contracts.Run) (RunPlan, error) {
	var plan RunPlan
	if _, err := o.Store.Get(ctx, "run_plan", r.RunID, &plan); err != nil {
		return plan, err
	}
	if plan.WorkspaceID != r.WorkspaceID || !reflect.DeepEqual(plan.CoverageTargets, r.CoverageTargets) {
		return plan, errors.New("RUN_PLAN_IDENTITY_MISMATCH")
	}
	if err := validateRunAssignments(r, plan); err != nil {
		return plan, err
	}
	return plan, nil
}

func validateRunAssignments(run contracts.Run, plan RunPlan) error {
	if len(run.Assignments) != len(plan.Cells) {
		return errors.New("RUN_ASSIGNMENT_CELL_INVALID")
	}
	byID := map[string]PlannedCase{}
	for _, cell := range plan.Cells {
		target := contracts.RunCoverageTarget{Platform: cell.Platform, RuntimeKind: cell.RuntimeKind, RequiredDeviceID: cell.RequiredDeviceID}
		if cell.CellID != runCellID(cell.TestID, target) || byID[cell.CellID].CellID != "" {
			return errors.New("RUN_PLAN_CELL_ID_INVALID")
		}
		byID[cell.CellID] = cell
	}
	seen := map[string]bool{}
	attempts := map[string]bool{}
	for _, assignment := range run.Assignments {
		cell, exists := byID[assignment.CellID]
		if !exists || seen[assignment.CellID] || assignment.AssignmentRevision > run.AssignmentRevision {
			return errors.New("RUN_ASSIGNMENT_CELL_INVALID")
		}
		if err := contracts.Validate("RunCellAssignment", assignment); err != nil {
			return err
		}
		seen[assignment.CellID] = true
		if assignment.DeviceID != "" && (!contains(run.DeviceIDs, assignment.DeviceID) || cell.RequiredDeviceID != "" && cell.RequiredDeviceID != assignment.DeviceID) {
			return errors.New("RUN_ASSIGNMENT_DEVICE_INVALID")
		}
		if len(assignment.AttemptIDs) > 0 && (assignment.DeviceID == "" || assignment.State == "pending" || assignment.State == "not_run") {
			return errors.New("RUN_ASSIGNMENT_ATTEMPT_INVALID")
		}
		for _, id := range assignment.AttemptIDs {
			if attempts[id] || !contains(run.AttemptIDs, id) {
				return errors.New("RUN_ASSIGNMENT_ATTEMPT_INVALID")
			}
			attempts[id] = true
		}
	}
	if len(attempts) != len(run.AttemptIDs) {
		return errors.New("RUN_ASSIGNMENT_ATTEMPT_INVALID")
	}
	return nil
}

func testApplies(test workersup.ManifestTest, device contracts.Device) bool {
	return (len(test.Options.Platforms) == 0 || contains(test.Options.Platforms, device.Platform)) && (len(test.Options.RuntimeKinds) == 0 || contains(test.Options.RuntimeKinds, device.Kind))
}
