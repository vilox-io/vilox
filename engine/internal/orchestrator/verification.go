package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"fmt"
)

type VerificationError struct {
	VerificationID string
	State          string
	Cause          error
}

func (e *VerificationError) Error() string { return e.Cause.Error() }
func (e *VerificationError) Unwrap() error { return e.Cause }

// SubmitVerification is the single high-level entry point used by Codex and
// MCP. It records the request facts, then either starts an already frozen
// definition or asks the planner for a draft and (by default) runs that draft.
// The low-level case.* and run.* methods remain available to Studio, but they
// are implementation steps rather than a second public authoring contract.
func (o *Orchestrator) SubmitVerification(ctx context.Context, workspace string, goal string, expected map[string]any, caseID string, definitionHash string, devices []string, budget map[string]any, userPath string, mock map[string]any, sourceRefs []string, knowledgeRoots []string, execute bool, borrowManualNetwork bool, allowFlaky bool, gateway *model.Gateway) (map[string]any, error) {
	if len(devices) == 0 {
		return nil, errors.New("VERIFICATION_DEVICES_REQUIRED")
	}
	seen := map[string]bool{}
	for _, device := range devices {
		if device == "" || seen[device] {
			return nil, errors.New("VERIFICATION_DEVICE_SELECTION_INVALID")
		}
		seen[device] = true
	}
	requestID := store.ID("verification")
	request := map[string]any{
		"verificationId": requestID,
		"workspaceId":    workspace,
		"goal":           goal,
		"expected":       expected,
		"caseId":         caseID,
		"definitionHash": definitionHash,
		"deviceIds":      devices,
		"budget":         budget,
		"userPath":       userPath,
		"mock":           mock,
		"sourceRefs":     sourceRefs,
		"knowledgeRoots": knowledgeRoots,
		"execute":        execute,
		"createdAt":      store.Now(),
	}
	if err := o.Store.Put(ctx, "verification_request", requestID, workspace, request); err != nil {
		return nil, err
	}
	fail := func(err error) (map[string]any, error) {
		request["state"], request["error"] = "failed", err.Error()
		if persistErr := o.Store.Put(ctx, "verification_request", requestID, workspace, request); persistErr != nil {
			err = errors.Join(err, persistErr)
		}
		return nil, &VerificationError{VerificationID: requestID, State: "failed", Cause: err}
	}

	if definitionHash == "" && caseID != "" {
		versions, err := o.Store.List(ctx, "case_version", workspace)
		if err != nil {
			return fail(err)
		}
		var selected contracts.CaseVersion
		for _, raw := range versions {
			var version contracts.CaseVersion
			if json.Unmarshal(raw, &version) != nil || version.CaseID != caseID {
				continue
			}
			if selected.CaseID == "" || version.Version > selected.Version {
				selected = version
			}
		}
		if selected.CaseID == "" {
			return fail(errors.New("CASE_VERSION_NOT_FOUND"))
		}
		definitionHash = selected.DefinitionHash
	}

	if definitionHash != "" {
		if len(mock) > 0 || userPath != "" {
			return fail(errors.New("MOCK_AND_PATH_REQUIRE_DRAFT_REVISION"))
		}
		run, err := o.Start(ctx, workspace, definitionHash, devices, "regression", allowFlaky, borrowManualNetwork)
		if err != nil {
			return fail(err)
		}
		request["definitionHash"] = definitionHash
		request["runId"] = run.RunID
		request["state"] = "running"
		if err := o.Store.Put(ctx, "verification_request", requestID, workspace, request); err != nil {
			return nil, &VerificationError{VerificationID: requestID, State: "running", Cause: err}
		}
		return map[string]any{"verificationId": requestID, "state": "running", "run": run}, nil
	}

	if goal == "" || len(goal) > 8000 {
		return fail(errors.New("VERIFICATION_GOAL_OR_DEFINITION_REQUIRED"))
	}
	if gateway == nil {
		return fail(errors.New("VERIFICATION_PLANNER_UNAVAILABLE"))
	}
	draft, err := o.PlanDraftWithContext(ctx, workspace, goal, expected, mock, userPath, sourceRefs, knowledgeRoots, budget, gateway)
	if err != nil {
		return fail(err)
	}
	request["state"] = "draft"
	request["draft"] = draft
	if draftMap, ok := draft.(map[string]any); ok {
		if caseID, ok := draftMap["caseId"].(string); ok && caseID != "" {
			var storedDraft map[string]any
			if _, getErr := o.Store.Get(ctx, "case_draft", caseID, &storedDraft); getErr == nil {
				request["contextDigest"] = storedDraft["contextDigest"]
				request["contextRefs"] = storedDraft["contextRefs"]
			}
		}
	}
	if err := o.Store.Put(ctx, "verification_request", requestID, workspace, request); err != nil {
		return nil, &VerificationError{VerificationID: requestID, State: "draft", Cause: err}
	}
	if !execute {
		return map[string]any{"verificationId": requestID, "state": "draft", "draft": draft}, nil
	}
	draftMap, ok := draft.(map[string]any)
	if !ok {
		return fail(errors.New("VERIFICATION_DRAFT_INVALID"))
	}
	plannedCase, _ := draftMap["caseId"].(string)
	if plannedCase == "" {
		return fail(errors.New("VERIFICATION_DRAFT_CASE_MISSING"))
	}
	run, err := o.TryDraftWithOptions(ctx, workspace, plannedCase, devices, borrowManualNetwork, allowFlaky)
	if err != nil {
		return fail(fmt.Errorf("verification draft execution: %w", err))
	}
	request["state"] = "running"
	request["runId"] = run.RunID
	if err := o.Store.Put(ctx, "verification_request", requestID, workspace, request); err != nil {
		return nil, &VerificationError{VerificationID: requestID, State: "running", Cause: err}
	}
	return map[string]any{"verificationId": requestID, "state": "running", "draft": draft, "run": run}, nil
}

func (o *Orchestrator) VerificationStatus(ctx context.Context, workspace, verificationID string) (map[string]any, error) {
	var request map[string]any
	if _, err := o.Store.Get(ctx, "verification_request", verificationID, &request); err != nil {
		return nil, err
	}
	if request["workspaceId"] != workspace {
		return nil, errors.New("FORBIDDEN")
	}
	protected, err := o.protectedValue(ctx, workspace, request)
	if err != nil {
		return nil, err
	}
	request, ok := protected.(map[string]any)
	if !ok {
		return nil, errors.New("VERIFICATION_REQUEST_CORRUPT")
	}
	if runID, _ := request["runId"].(string); runID != "" {
		run, err := o.Status(ctx, workspace, runID)
		if err != nil {
			return nil, err
		}
		protectedRun, err := o.protectedValue(ctx, workspace, run)
		if err != nil {
			return nil, err
		}
		request["run"] = protectedRun
	}
	return request, nil
}

func (o *Orchestrator) VerificationReport(ctx context.Context, workspace, verificationID string) (map[string]any, error) {
	request, err := o.VerificationStatus(ctx, workspace, verificationID)
	if err != nil {
		return nil, err
	}
	runID, _ := request["runId"].(string)
	if runID == "" {
		return map[string]any{"verificationId": verificationID, "state": request["state"], "request": request, "reportAvailable": false}, nil
	}
	report, err := o.Report(ctx, workspace, runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			request["reportAvailable"] = false
			return map[string]any{"verificationId": verificationID, "state": request["state"], "request": request, "reportAvailable": false}, nil
		}
		return nil, err
	}
	return map[string]any{"verificationId": verificationID, "state": request["state"], "request": request, "reportAvailable": true, "report": report}, nil
}
