package runanalysis

import (
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

type DiagnosisInput struct {
	contracts.FailureTriage
	AppID  string
	Device contracts.RunDeviceSnapshot
	Cell   rundir.CellResult
	Failed *rundir.Step
}

// Group only within one immutable run. The same observed target and verdict
// can occur in different files. Keep ungrounded failures local to their case.
type diagnosisKey struct {
	app, status, category, code, action, assertion       string
	platform, packageID                                  string
	target, matcher, expected, actual                    string
	reference                                            string
	negated                                              bool
	step                                                 int64
	caseID, gaps, effect, previousAction, previousEffect string

	author                               contracts.TraceAuthorFailure
	difference                           contracts.TraceDifference
	conditions, relation, observationGap string
	matched, uncertain                   int64
}

func observedKey(app string, device contracts.RunDeviceSnapshot, cell rundir.CellResult, detail DiagnosisInput) diagnosisKey {
	facts := detail.Facts
	network := facts.Network
	if facts.Observations.Count > 0 {
		network = facts.Observations.Network
		if facts.Observations.AggregationGap != "" && facts.Observations.DetailNetwork != nil {
			// The merged total is unusable once the window cannot be summed;
			// group by the cited sample step instead of a zero trace.
			network = *facts.Observations.DetailNetwork
		}
	}
	key := diagnosisKey{
		app: app, status: cell.Status, category: facts.Category, code: facts.Code,
		platform: device.Platform,
		action:   facts.Action, assertion: facts.AssertionKind, step: facts.Step,
		effect: facts.NativeEffect, gaps: strings.Join(facts.Gaps, "\x00"), difference: detail.Comparison,
		conditions: strings.Join(network.Conditions, "\x00"),
		matched:    network.Matched, uncertain: network.Uncertain,
		relation: facts.Observations.Relation, observationGap: facts.Observations.AggregationGap,
	}
	if cell.App != nil {
		key.packageID = cell.App.PackageID
	}
	if facts.PrecedingInput != nil {
		key.previousAction = facts.PrecedingInput.Action
		key.previousEffect = facts.PrecedingInput.Effect
	}
	if step := detail.Failed; step != nil {
		key.target = step.Target
		if check := step.Assertion; check != nil {
			key.matcher, key.negated = check.Matcher, check.Negated
			key.expected, key.actual = check.Expected, check.Actual
			if key.target == "" {
				key.target = check.ID
			}
		}
		if review := step.Review; review != nil {
			key.reference = review.ReferenceKey
		}
	}
	if facts.AuthorFailure != nil {
		key.author = *facts.AuthorFailure
	}
	hasTarget := key.target != "" || key.expected != "" || key.conditions != "" || key.reference != ""
	hasCauseCode := key.author.MessageCode != "" || key.author.CauseCode != ""
	if (!hasTarget && !hasCauseCode) || cell.EvidenceIncomplete || facts.Code == "" || app == "" {
		key.caseID = cell.CaseID
	}
	return key
}

func Groups(observations []DiagnosisInput) []contracts.DiagnosisGroup {
	groups := []contracts.DiagnosisGroup{}
	indices := map[diagnosisKey]int{}
	for _, detail := range observations {
		facts, device, cell := detail.Facts, detail.Device, detail.Cell
		key := observedKey(detail.AppID, device, cell, detail)
		index, exists := indices[key]
		if !exists {
			index = len(groups)
			indices[key] = index
			groups = append(groups, contracts.DiagnosisGroup{
				Category: facts.Category, Code: facts.Code, Action: facts.Action,
				AssertionKind: facts.AssertionKind, Step: facts.Step, Gaps: facts.Gaps,
				AuthorFailure: facts.AuthorFailure, Evidence: detail.Evidence,
				NextCheck: facts.NextCheck, Comparison: detail.Comparison,
			})
		}
		group := &groups[index]
		group.Members = append(group.Members, contracts.RunCell{
			CaseID: cell.CaseID, CasePath: cell.CasePath, TestID: cell.TestID, Title: cell.Title, App: cell.App,
			DeviceID: cell.DeviceID, Status: cell.Status, Attempt: int64(cell.Attempt),
			Attempts: int64(cell.Attempts), PassedAttempts: int64(cell.PassedAttempts),
			FailedStep: int64(cell.FailedStep), DurationMs: cell.DurationMs,
			EvidenceIncomplete: cell.EvidenceIncomplete, Reason: facts.Code,
		})
	}
	sort.SliceStable(groups, func(i, j int) bool {
		return len(groups[i].Members) > len(groups[j].Members)
	})
	return groups
}
