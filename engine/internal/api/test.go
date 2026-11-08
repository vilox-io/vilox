package api

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/orchestrator"
)

func (s *Server) testOperation(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	x := r.Params
	ws := r.WorkspaceID
	switch r.Method {
	case "ai.lock.review":
		revision, err := decodeParams[int64](x["expectedRevision"])
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.ReviewAILock(ctx, ws, str(x, "proposalId"), revision)
	case "run.triage":
		return s.Orchestrator.TriageFailure(ctx, ws, str(x, "runId"), str(x, "attemptId"))
	case "case.prepareDraft":
		revision, err := decodeParams[int64](x["expectedRevision"])
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.PrepareDraft(ctx, ws, str(x, "caseId"), revision, str(x, "kind"), str(x, "project"))
	case "case.qualify":
		revision, err := decodeParams[int64](x["expectedRevision"])
		if err != nil {
			return nil, err
		}
		sessions, err := s.selectedNetworkSessions(ctx, p, r)
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.QualifyDraftPrepared(ctx, ws, str(x, "caseId"), revision, stringsParam(x, "deviceIds"), sessions, str(x, "project"), str(x, "definitionHash"))
	case "case.tryDraft":
		revision, err := decodeParams[int64](x["expectedRevision"])
		if err != nil {
			return nil, err
		}
		networkSessions, err := s.selectedNetworkSessions(ctx, p, r)
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.TryDraftPrepared(ctx, ws, str(x, "caseId"), revision, stringsParam(x, "deviceIds"), networkSessions, str(x, "project"), str(x, "definitionHash"))
	case "case.planDraft":
		return s.Orchestrator.PlanDraft(ctx, ws, str(x, "goal"), s.Model)
	case "case.get":
		var draft map[string]any
		revision, err := s.Store.GetScoped(ctx, "case_draft", str(x, "caseId"), ws, &draft)
		if err != nil {
			return nil, err
		}
		actual, valid := contracts.JSONInteger(draft["revision"])
		if draft["caseId"] != str(x, "caseId") || draft["workspaceId"] != ws || !valid || actual != revision {
			return nil, errors.New("DRAFT_SNAPSHOT_IDENTITY_MISMATCH")
		}
		return draft, nil
	case "case.list":
		drafts, e := s.Orchestrator.Drafts(ctx, ws)
		if e != nil {
			return nil, e
		}
		versions, e := s.Store.List(ctx, "case_version", ws)
		return map[string]any{"drafts": drafts, "versions": versions}, e
	case "case.save":
		var e error
		var expected *int64
		if value, exists := x["expectedRevision"]; exists {
			var revision int64
			if revision, e = decodeParams[int64](value); e != nil {
				return nil, e
			}
			expected = &revision
		}
		return s.Orchestrator.SaveDraft(ctx, ws, str(x, "caseId"), str(x, "title"), str(x, "source"), str(x, "sourceKind"), object(x, "mockScopes"), expected)
	case "case.collect":
		return s.Orchestrator.Collect(ctx, ws, stringsParam(x, "entryPoints"), object(x, "config"), str(x, "project"))
	case "case.freeze":
		var expected *int64
		if value, exists := x["expectedRevision"]; exists {
			revision, err := decodeParams[int64](value)
			if err != nil {
				return nil, err
			}
			expected = &revision
		}
		return s.Orchestrator.Freeze(ctx, ws, str(x, "caseId"), str(x, "collectionId"), expected, str(x, "project"))
	case "verification.submit":
		var documentRefs []string
		if value, exists := x["documentRefs"]; exists {
			decoded, err := decodeParams[[]string](value)
			if err != nil {
				return nil, err
			}
			documentRefs = decoded
		}
		var base *contracts.CaseDraftBase
		if value, exists := x["baseCase"]; exists {
			decoded, err := decodeParams[contracts.CaseDraftBase](value)
			if err != nil {
				return nil, err
			}
			base = &decoded
		}
		execute := true
		if _, exists := x["execute"]; exists {
			execute = boolean(x, "execute")
		}
		networkSessions, selectionErr := s.selectedNetworkSessions(ctx, p, r)
		if selectionErr != nil {
			return nil, selectionErr
		}
		return s.Orchestrator.SubmitVerification(ctx, ws, str(x, "goal"), object(x, "expected"), str(x, "caseId"), str(x, "definitionHash"), stringsParam(x, "deviceIds"), str(x, "userPath"), object(x, "mock"), documentRefs, execute, networkSessions, boolean(x, "allowFlaky"), base, s.Model, str(x, "project"))
	case "verification.status":
		return s.Orchestrator.VerificationStatus(ctx, ws, str(x, "verificationId"))
	case "verification.report":
		return s.Orchestrator.VerificationReport(ctx, ws, str(x, "verificationId"))
	case "case.exportTS":
		revision, err := decodeParams[int64](x["expectedRevision"])
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.ExportDraft(ctx, ws, str(x, "caseId"), revision)
	case "run.assign":
		revision, err := decodeParams[int64](x["expectedAssignmentRevision"])
		if err != nil {
			return nil, err
		}
		assignments, err := decodeParams[[]contracts.RunAssignmentChange](x["assignments"])
		if err != nil {
			return nil, err
		}
		sessions, err := s.selectedNetworkSessions(ctx, p, r)
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.Assign(ctx, ws, str(x, "runId"), revision, assignments, sessions)
	case "run.start":
		targets, err := decodeParams[[]contracts.RunCoverageTarget](x["coverageTargets"])
		if err != nil {
			return nil, err
		}
		networkSessions, selectionErr := s.selectedNetworkSessions(ctx, p, r)
		if selectionErr != nil {
			return nil, selectionErr
		}
		kind := str(x, "kind")
		if kind == "" {
			kind = "regression"
		}
		return s.Orchestrator.Start(ctx, ws, str(x, "definitionHash"), stringsParam(x, "deviceIds"), kind, orchestrator.StartOptions{CoverageTargets: targets, AllowFlaky: boolean(x, "allowFlaky"), NetworkSessions: networkSessions, Debug: boolean(x, "debug"), SourceRunID: str(x, "sourceRunId")})
	case "run.list":
		limit, err := decodeParams[int](x["limit"])
		if err != nil {
			return nil, err
		}
		return s.studioPage(ctx, ws, "runs", str(x, "cursor"), limit)
	case "run.details":
		return s.Orchestrator.Details(ctx, ws, str(x, "runId"))
	case "run.trace":
		return s.runTrace(ctx, r)
	case "run.status":
		return s.Orchestrator.Status(ctx, ws, str(x, "runId"))
	case "run.cancelDevice":
		return s.Orchestrator.CancelDevice(ctx, ws, str(x, "runId"), str(x, "deviceId"))
	case "run.cancel":
		return s.Orchestrator.Cancel(ctx, ws, str(x, "runId"))
	case "attempt.op":
		return s.Orchestrator.Op(ctx, p, ws, str(x, "attemptId"), str(x, "operation"), object(x, "params"))
	case "goal.get":
		return s.Orchestrator.Goal(ctx, ws, str(x, "attemptId"), str(x, "operationId"))
	case "goal.decide":
		answers, err := decodeParams[[]contracts.GoalAnswer](x["answers"])
		if err != nil {
			return nil, err
		}
		return nil, s.Orchestrator.DecideGoal(ctx, ws, str(x, "attemptId"), str(x, "operationId"), str(x, "decisionId"), answers)
	case "model.get":
		return s.Model.Configuration(ctx, ws)
	case "model.configure":
		return s.Model.Configure(ctx, ws, x)
	case "explore.prepare":
		goal, err := decodeParams[contracts.ExplorationSpec](x)
		if err != nil {
			return nil, err
		}
		return s.Orchestrator.PrepareExploration(ctx, ws, stringsParam(x, "deviceIds"), goal)
	case "explore.start":
		networkSessions, selectionErr := s.selectedNetworkSessions(ctx, p, r)
		if selectionErr != nil {
			return nil, selectionErr
		}
		return s.Orchestrator.Explore(ctx, ws, str(x, "definitionHash"), networkSessions)
	case "model.review":
		return s.Orchestrator.ModelReview(ctx, ws, str(x, "attemptId"), str(x, "obligationId"), s.Model)
	default:
		return nil, errors.New("UNKNOWN_METHOD")
	}
}

func (s *Server) selectedNetworkSessions(ctx context.Context, p authz.Principal, r contracts.APIRequest) (map[string]string, error) {
	selected, err := decodeParams[map[string]string](r.Params["networkSessions"])
	if err != nil {
		return nil, err
	}
	if len(selected) > 0 && !p.IsOperator() && p.Kind != "desktop" && p.Kind != "cli" {
		w, err := s.workspace(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		if w.Policy["unattendedBorrowManualNet"] != true {
			return nil, errors.New("NETWORK_BORROW_POLICY_DENIED")
		}
	}
	return selected, nil
}
