package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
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
func (o *Orchestrator) SubmitVerification(ctx context.Context, workspace string, goal string, expected map[string]any, caseID string, definitionHash string, devices []string, userPath string, mock map[string]any, documentRefs []string, execute bool, networkSessions map[string]string, allowFlaky bool, base *contracts.CaseDraftBase, gateway *model.Gateway, project string) (map[string]any, error) {
	if project != "" && (caseID != "" || definitionHash != "") {
		return nil, errors.New("FROZEN_PROJECT_SELECTION_NOT_ALLOWED")
	}
	if base != nil && (goal == "" || caseID != "" || definitionHash != "" || base.CaseID == "" || base.Revision < 1) {
		return nil, errors.New("VERIFICATION_BASE_CASE_INVALID")
	}
	draftOnly := !execute && goal != "" && caseID == "" && definitionHash == ""
	if len(devices) == 0 && !draftOnly {
		return nil, errors.New("VERIFICATION_DEVICES_REQUIRED")
	}
	if devices == nil {
		devices = []string{}
	}
	seen := map[string]bool{}
	for _, device := range devices {
		if device == "" || seen[device] {
			return nil, errors.New("VERIFICATION_DEVICE_SELECTION_INVALID")
		}
		seen[device] = true
	}
	if caseID != "" && definitionHash != "" {
		return nil, errors.New("VERIFICATION_FROZEN_SELECTOR_AMBIGUOUS")
	}
	if (caseID != "" || definitionHash != "") && (goal != "" || len(expected) > 0 || userPath != "" || len(mock) > 0 || len(documentRefs) > 0) {
		return nil, errors.New("FROZEN_VERIFICATION_CONTEXT_NOT_ALLOWED")
	}
	requestID := store.ID("verification")
	request := map[string]any{
		"verificationId":  requestID,
		"workspaceId":     workspace,
		"goal":            goal,
		"expected":        expected,
		"caseId":          caseID,
		"definitionHash":  definitionHash,
		"deviceIds":       devices,
		"userPath":        userPath,
		"mock":            mock,
		"documentRefs":    documentRefs,
		"execute":         execute,
		"networkSessions": networkSessions,
		"createdAt":       store.Now(),
	}
	if base != nil {
		request["baseCase"] = *base
	}
	if project != "" {
		request["project"] = project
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
		if !execute {
			w, err := o.Workspace(ctx, workspace)
			if err != nil {
				return fail(err)
			}
			if w.WorkspaceID != workspace {
				return fail(errors.New("FORBIDDEN"))
			}
			var definition workersup.Definition
			if _, err := o.Store.Get(ctx, "definition", definitionHash, &definition); err != nil {
				return fail(err)
			}
			if definition.WorkspaceID != workspace {
				return fail(errors.New("FORBIDDEN"))
			}
			if definition.DefinitionHash != definitionHash {
				return fail(errors.New("DEFINITION_IDENTITY_MISMATCH"))
			}
			if err := o.validateDefinition(ctx, definition, "regression"); err != nil {
				return fail(err)
			}
			if err := o.validateProjectDevices(ctx, definition, devices); err != nil {
				return fail(err)
			}
			targets, err := o.selectedCoverageTargets(ctx, devices, false)
			if err != nil {
				return fail(err)
			}
			plan, err := makeRunPlan(contracts.Run{WorkspaceID: workspace, DefinitionHash: definitionHash, DeviceIDs: devices, CoverageTargets: targets}, definition)
			if err != nil {
				return fail(err)
			}
			request["definitionHash"], request["state"], request["plan"] = definitionHash, "planned", plan
			if err := o.Store.Put(ctx, "verification_request", requestID, workspace, request); err != nil {
				return nil, &VerificationError{VerificationID: requestID, State: "planned", Cause: err}
			}
			return map[string]any{"verificationId": requestID, "state": "planned", "plan": plan}, nil
		}
		targets, err := o.selectedCoverageTargets(ctx, devices, false)
		if err != nil {
			return fail(err)
		}
		run, err := o.startRun(ctx, workspace, definitionHash, devices, "regression", StartOptions{CoverageTargets: targets, AllowFlaky: allowFlaky, NetworkSessions: networkSessions}, &runAdmission{request: request})
		if err != nil {
			return fail(err)
		}
		return map[string]any{"verificationId": requestID, "state": "running", "run": run}, nil
	}

	if goal == "" || len(goal) > 8000 {
		return fail(errors.New("VERIFICATION_GOAL_OR_DEFINITION_REQUIRED"))
	}
	if gateway == nil {
		return fail(errors.New("VERIFICATION_PLANNER_UNAVAILABLE"))
	}
	draft, err := o.PlanDraftWithContext(ctx, workspace, goal, expected, mock, userPath, documentRefs, base, gateway)
	if err != nil {
		return fail(err)
	}
	request["state"] = "draft"
	request["draft"] = draft
	if draftMap, ok := draft.(map[string]any); ok {
		request["contextDigest"] = draftMap["contextDigest"]
		request["contextRefs"] = draftMap["contextRefs"]
		if execute {
			review, err := draftIterationNeedsReview(draftMap)
			if err != nil {
				return fail(err)
			}
			if review {
				request["state"] = "review_required"
			}
		}
	}
	if err := o.Store.Put(ctx, "verification_request", requestID, workspace, request); err != nil {
		return nil, &VerificationError{VerificationID: requestID, State: "draft", Cause: err}
	}
	if !execute || request["state"] == "review_required" {
		return map[string]any{"verificationId": requestID, "state": request["state"], "draft": draft}, nil
	}
	draftMap, ok := draft.(map[string]any)
	if !ok {
		return fail(errors.New("VERIFICATION_DRAFT_INVALID"))
	}
	plannedCase, _ := draftMap["caseId"].(string)
	if plannedCase == "" {
		return fail(errors.New("VERIFICATION_DRAFT_CASE_MISSING"))
	}
	plannedRevision, ok := draftMap["revision"].(int64)
	if !ok || plannedRevision < 1 {
		return fail(errors.New("VERIFICATION_DRAFT_REVISION_INVALID"))
	}
	collected, err := o.collectDraftDefinition(ctx, workspace, plannedCase, plannedRevision, project)
	if err != nil {
		return fail(err)
	}
	targets, err := o.selectedCoverageTargets(ctx, devices, false)
	if err != nil {
		return fail(err)
	}
	run, err := o.startRun(ctx, workspace, collected.definition.DefinitionHash, devices, "draft", StartOptions{CoverageTargets: targets, AllowFlaky: allowFlaky, NetworkSessions: networkSessions}, &runAdmission{request: request, draft: &collected})
	if err != nil {
		return fail(err)
	}
	return map[string]any{"verificationId": requestID, "state": "running", "draft": draft, "run": run}, nil
}

// This is part of the run admission transaction, not another task owner. The
// exact request and collected draft must still be current before any dispatch.
type runAdmission struct {
	request map[string]any
	draft   *collectedDraftDefinition
}

func (o *Orchestrator) runAdmissionDocuments(ctx context.Context, run contracts.Run, admission runAdmission) ([]store.Doc, error) {
	if admission.request == nil {
		if admission.draft == nil || run.Kind != "draft" && run.Kind != "qualification" || admission.draft.definition.DefinitionHash != run.DefinitionHash {
			return nil, errors.New("DRAFT_ADMISSION_MISMATCH")
		}
		return []store.Doc{admission.draft.guard}, nil
	}
	id, _ := admission.request["verificationId"].(string)
	var current map[string]any
	revision, err := o.Store.GetInWorkspace(ctx, "verification_request", id, run.WorkspaceID, &current)
	if err != nil {
		return nil, err
	}
	if id == "" || current["verificationId"] != id || current["workspaceId"] != run.WorkspaceID || current["execute"] != true || !sameVerificationSnapshot(current, admission.request) || !sameVerificationSnapshot(current["deviceIds"], run.DeviceIDs) {
		return nil, errors.New("VERIFICATION_ADMISSION_MISMATCH")
	}
	if current["runId"] != nil {
		return nil, errors.New("VERIFICATION_RUN_ALREADY_ADMITTED")
	}
	docs := []store.Doc{}
	if admission.draft != nil {
		if run.Kind != "draft" || current["state"] != "draft" || admission.draft.definition.DefinitionHash != run.DefinitionHash || !sameVerificationSnapshot(current["draft"], admission.draft.snapshot) {
			return nil, errors.New("VERIFICATION_DRAFT_SNAPSHOT_CHANGED")
		}
		if err := validateAutomaticDraft(admission.draft.snapshot); err != nil {
			return nil, err
		}
		docs = append(docs, admission.draft.guard)
	} else if run.Kind != "regression" || current["state"] != nil || getString(current, "definitionHash") != "" && current["definitionHash"] != run.DefinitionHash {
		return nil, errors.New("VERIFICATION_ADMISSION_MISMATCH")
	}
	current["definitionHash"], current["runId"], current["state"] = run.DefinitionHash, run.RunID, "running"
	docs = append(docs, store.Doc{Kind: "verification_request", ID: id, Workspace: run.WorkspaceID, Value: current, Expected: &revision})
	return docs, nil
}

func (o *Orchestrator) VerificationStatus(ctx context.Context, workspace, verificationID string) (map[string]any, error) {
	var request map[string]any
	if _, err := o.Store.Get(ctx, "verification_request", verificationID, &request); err != nil {
		return nil, err
	}
	if request["workspaceId"] != workspace {
		return nil, errors.New("FORBIDDEN")
	}
	if runID, _ := request["runId"].(string); runID != "" {
		run, err := o.Status(ctx, workspace, runID)
		if err != nil {
			return nil, err
		}
		request["run"] = run
		request["state"] = run.Lifecycle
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

func sameVerificationSnapshot(left, right any) bool {
	a, aErr := json.Marshal(left)
	b, bErr := json.Marshal(right)
	return aErr == nil && bErr == nil && bytes.Equal(a, b)
}
