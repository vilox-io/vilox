package orchestrator

import (
	"context"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"gopkg.in/yaml.v3"
)

// Only the controlled Flow language can prove its dependency closure. An
// arbitrary TS program may call an external service without using Engine.
func qualificationSource(source string) error {
	var flow struct {
		Requires map[string]any `yaml:"requires"`
		Setup    []any          `yaml:"setup"`
		Steps    []any          `yaml:"steps"`
		Cleanup  []any          `yaml:"cleanup"`
	}
	if err := yaml.Unmarshal([]byte(source), &flow); err != nil {
		return err
	}
	if len(flow.Setup) == 0 {
		return errors.New("QUALIFICATION_SETUP_REQUIRED")
	}
	if len(flow.Cleanup) == 0 {
		return errors.New("QUALIFICATION_CLEANUP_REQUIRED")
	}
	if len(flow.Requires) == 0 {
		return errors.New("QUALIFICATION_CHECK_REQUIRED")
	}
	for _, step := range append(append(append([]any{}, flow.Setup...), flow.Steps...), flow.Cleanup...) {
		if operation, ok := step.(string); ok {
			if operation != "launch" && operation != "terminate" {
				return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
			}
			continue
		}
		operation, ok := step.(map[string]any)
		if !ok || len(operation) != 1 {
			return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
		}
		for name := range operation {
			switch name {
			case "act":
				return errors.New("QUALIFICATION_MODEL_DEPENDENCY")
			case "tap", "type", "wait", "until", "scroll", "key", "swipe", "gesture", "check", "web":
			default:
				return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
			}
		}
	}
	return nil
}

func validateQualificationDefinition(definition workersup.Definition) error {
	policy, ok := definition.Config["qualification"].(map[string]any)
	authoring, authoringOK := definition.Config["authoring"].(map[string]any)
	if !ok || policy["modelPolicy"] != "forbidden" || policy["mode"] != "zero-model" || !authoringOK || authoring["kind"] != "flow" {
		return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
	}
	if caseID, _ := policy["caseId"].(string); caseID == "" {
		return errors.New("QUALIFICATION_CASE_REQUIRED")
	}
	if revision, valid := contracts.JSONInteger(policy["revision"]); !valid || revision < 1 {
		return errors.New("QUALIFICATION_CASE_REQUIRED")
	}
	return qualificationSource(getString(authoring, "flowSource"))
}

func (o *Orchestrator) QualifyDraft(ctx context.Context, workspace, caseID string, revision int64, devices []string, sessions map[string]string) (contracts.Run, error) {
	draft, snapshot, actual, err := o.readCollectionDraft(ctx, workspace, caseID, revision)
	if err != nil {
		return contracts.Run{}, err
	}
	if draft.SourceKind != "flow" {
		return contracts.Run{}, errors.New("QUALIFICATION_TYPESCRIPT_DEPENDENCIES_UNPROVEN")
	}
	if err = qualificationSource(draft.Source); err != nil {
		return contracts.Run{}, err
	}
	config, err := draftCollectionConfig(draft)
	if err != nil {
		return contracts.Run{}, err
	}
	config["qualification"] = map[string]any{"caseId": caseID, "revision": actual, "mode": "zero-model", "modelPolicy": "forbidden"}
	definition, err := o.Collect(ctx, workspace, []string{}, config, draft.Source, draft.Inputs)
	if err != nil {
		return contracts.Run{}, err
	}
	collected := collectedDraftDefinition{definition: definition, snapshot: snapshot, guard: store.Doc{Kind: "case_draft", ID: caseID, Workspace: workspace, Expected: &actual, ReadOnly: true}}
	return o.startRun(ctx, workspace, definition.DefinitionHash, devices, "qualification", false, sessions, &runAdmission{draft: &collected})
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
		valid := cell.Applicable && cell.Verdict.Headline == "pass"
		for _, attempt := range attempts {
			if attempt.TestID == cell.TestID && attempt.DeviceID == cell.DeviceID {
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
		coverage = append(coverage, map[string]any{"testId": cell.TestID, "deviceId": cell.DeviceID, "state": state, "attempts": count})
	}
	if applicable == 0 || runCleanupUnresolved(run.Cleanup) || run.Verdict.Headline != "pass" {
		status = "not_qualified"
	}
	return map[string]any{"status": status, "caseId": policy["caseId"], "revision": policy["revision"], "mode": "zero-model", "modelPolicy": "forbidden", "dependencyProof": "controlled-flow", "freshAttemptsRequired": 2, "coverage": coverage}, nil
}

func inferenceOperation(operation string) bool {
	return strings.HasPrefix(operation, "agent.")
}
