package orchestrator

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

func validateQualificationDefinition(definition workersup.Definition) error {
	policy, ok := definition.Config["qualification"].(map[string]any)
	authoring, authoringOK := definition.Config["authoring"].(map[string]any)
	if !ok || policy["modelPolicy"] != "forbidden" || policy["mode"] != "zero-model" || !authoringOK || authoring["kind"] != "typescript" {
		return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
	}
	if caseID, _ := policy["caseId"].(string); caseID == "" {
		return errors.New("QUALIFICATION_CASE_REQUIRED")
	}
	if revision, valid := contracts.JSONInteger(policy["revision"]); !valid || revision < 1 {
		return errors.New("QUALIFICATION_CASE_REQUIRED")
	}
	return workersup.ValidateQualification(definition)
}

func (o *Orchestrator) QualifyDraft(ctx context.Context, workspace, caseID string, revision int64, devices []string, sessions map[string]string, project string) (contracts.Run, error) {
	return o.QualifyDraftPrepared(ctx, workspace, caseID, revision, devices, sessions, project, "")
}

func (o *Orchestrator) QualifyDraftPrepared(ctx context.Context, workspace, caseID string, revision int64, devices []string, sessions map[string]string, project, definitionHash string) (contracts.Run, error) {
	return o.startDraftDefinition(ctx, workspace, caseID, revision, "qualification", devices, sessions, project, definitionHash)
}

func qualificationProof(run contracts.Run, definition workersup.Definition, attempts []contracts.Attempt, matrix []CaseResult) (map[string]any, error) {
	if err := validateQualificationDefinition(definition); err != nil {
		return nil, err
	}
	policy := definition.Config["qualification"].(map[string]any)
	status := "qualified"
	coverage := []map[string]any{}
	applicable := 0
	if len(matrix) == 0 {
		status = "not_qualified"
	}
	for _, cell := range matrix {
		count := 0
		valid := cell.Applicable && cell.RequiredDeviceID != "" && cell.DeviceID == cell.RequiredDeviceID && cell.Verdict.Headline == "pass"
		for _, attempt := range attempts {
			if attempt.CellID == cell.CellID {
				count++
				valid = valid && attempt.Lifecycle == "completed" && attempt.Verdict.Headline == "pass" && !interruptedAttempt(attempt)
			}
		}
		valid = valid && count == 2
		state := "not_applicable"
		if cell.Applicable {
			applicable++
			state = "qualified"
		}
		if cell.Applicable && !valid {
			state = "not_qualified"
			status = "not_qualified"
		}
		coverage = append(coverage, map[string]any{"cellId": cell.CellID, "platform": cell.Platform, "runtimeKind": cell.RuntimeKind, "requiredDeviceId": cell.RequiredDeviceID, "testId": cell.TestID, "deviceId": cell.DeviceID, "state": state, "attempts": count})
	}
	if applicable == 0 || runCleanupUnresolved(run.Cleanup) || run.Verdict.Headline != "pass" {
		status = "not_qualified"
	}
	return map[string]any{"status": status, "caseId": policy["caseId"], "revision": policy["revision"], "mode": "zero-model", "modelPolicy": "forbidden", "dependencyProof": "typescript-sdk-closure", "freshAttemptsRequired": 2, "coverage": coverage}, nil
}

func inferenceOperation(operation string) bool {
	return strings.HasPrefix(operation, "agent.")
}
