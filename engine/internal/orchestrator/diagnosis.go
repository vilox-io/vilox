package orchestrator

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func (o *Orchestrator) DiagnoseFileRun(ctx context.Context, workspace, runID string) (contracts.RunDiagnosis, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return contracts.RunDiagnosis{}, err
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return contracts.RunDiagnosis{}, err
	}
	return diagnoseRun(ctx, w.Root, run)
}

// Group only within one immutable run. The same observed target and verdict
// can occur in different files. Keep ungrounded failures local to their case.
type diagnosisKey struct {
	app, status, category, code, action, assertion       string
	target, matcher, expected, actual                    string
	negated                                              bool
	step                                                 int64
	caseID, gaps, effect, previousAction, previousEffect string
	author                                               contracts.TraceAuthorFailure
	difference                                           contracts.TraceDifference
	conditions, relation, observationGap                 string
	matched, uncertain                                   int64
}

func observedKey(app string, cell rundir.CellResult, detail inspectedAttempt) diagnosisKey {
	facts := detail.Facts
	network := facts.Network
	if facts.Observations.Count > 0 {
		network = facts.Observations.Network
	}
	key := diagnosisKey{
		app: app, status: cell.Status, category: facts.Category, code: facts.Code,
		action: facts.Action, assertion: facts.AssertionKind, step: facts.Step,
		effect: facts.NativeEffect, gaps: strings.Join(facts.Gaps, "\x00"), difference: detail.Comparison,
		conditions: strings.Join(network.Conditions, "\x00"),
		matched:    network.Matched, uncertain: network.Uncertain,
		relation: facts.Observations.Relation, observationGap: facts.Observations.AggregationGap,
	}
	if facts.PrecedingInput != nil {
		key.previousAction = facts.PrecedingInput.Action
		key.previousEffect = facts.PrecedingInput.Effect
	}
	if step := detail.failed; step != nil {
		key.target = step.Target
		if check := step.Assertion; check != nil {
			key.matcher, key.negated = check.Matcher, check.Negated
			key.expected, key.actual = check.Expected, check.Actual
		}
	}
	if facts.AuthorFailure != nil {
		key.author = *facts.AuthorFailure
	}
	hasTarget := key.target != "" || key.expected != "" || key.conditions != ""
	hasCauseCode := key.author.MessageCode != "" || key.author.CauseCode != ""
	if (!hasTarget && !hasCauseCode) || cell.EvidenceIncomplete || facts.Code == "" || app == "" {
		key.caseID = cell.CaseID
	}
	return key
}

func diagnoseRun(ctx context.Context, root string, run *rundir.Run) (contracts.RunDiagnosis, error) {
	record := run.Record()
	if !rundir.Terminal(record.Status) {
		return contracts.RunDiagnosis{}, errors.New("RUN_NOT_FINISHED")
	}
	inputs, err := inspectRunInputs(ctx, root, run)
	if err != nil {
		return contracts.RunDiagnosis{}, err
	}
	result := contracts.RunDiagnosis{
		RunID: run.ID(), Inputs: inputs, Groups: []contracts.DiagnosisGroup{},
		Devices: []contracts.RunDeviceSnapshot{}, AppBuild: record.App.Build, AppCommit: record.App.Commit,
	}
	if record.Snapshot != nil {
		result.Devices = append(result.Devices, record.Snapshot.Devices...)
	}
	apps := map[string]string{}
	for _, item := range record.Cases {
		apps[item.CaseID] = item.AppID
	}
	history := newTraceHistory(root)
	indices := map[diagnosisKey]int{}
	for _, cell := range rundir.Matrix(record, run.Results()) {
		if !rundir.NeedsRerun(cell.Status) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return contracts.RunDiagnosis{}, err
		}
		detail := history.diagnoseCell(run, cell)
		facts := detail.Facts
		key := observedKey(apps[cell.CaseID], cell, detail)
		index, exists := indices[key]
		if !exists {
			index = len(result.Groups)
			indices[key] = index
			result.Groups = append(result.Groups, contracts.DiagnosisGroup{
				Category: facts.Category, Code: facts.Code, Action: facts.Action,
				AssertionKind: facts.AssertionKind, Step: facts.Step, Gaps: facts.Gaps,
				NextCheck: facts.NextCheck, Comparison: detail.Comparison,
			})
		}
		group := &result.Groups[index]
		group.Members = append(group.Members, contracts.RunCell{
			CaseID: cell.CaseID, CasePath: cell.CasePath, TestID: cell.TestID, Title: cell.Title,
			DeviceID: cell.DeviceID, Status: cell.Status, Attempt: int64(cell.Attempt),
			Attempts: int64(cell.Attempts), PassedAttempts: int64(cell.PassedAttempts),
			FailedStep: int64(cell.FailedStep), DurationMs: cell.DurationMs,
			EvidenceIncomplete: cell.EvidenceIncomplete, Reason: facts.Code,
		})
	}
	sort.SliceStable(result.Groups, func(i, j int) bool {
		return len(result.Groups[i].Members) > len(result.Groups[j].Members)
	})
	return result, nil
}

func (h *traceHistory) diagnoseCell(run *rundir.Run, cell rundir.CellResult) inspectedAttempt {
	if cell.Status == rundir.StatusUnstable {
		// Matrix selects the failed attempt while preserving the mixed verdict.
		cell.Status = rundir.StatusFailed
	}
	detail, err := h.inspectAttempt(run, cell, "")
	if err == nil {
		return detail
	}
	facts := failureFacts(run.Record(), cell, nil, -1, contracts.FailureTriageEvidence{})
	facts.Gaps = append(facts.Gaps, "ATTEMPT_UNREADABLE")
	return inspectedAttempt{FailureTriage: contracts.FailureTriage{
		Facts:      facts,
		Comparison: contracts.TraceDifference{Status: "unavailable", Reason: "无法读取该次尝试的证据"},
	}}
}
