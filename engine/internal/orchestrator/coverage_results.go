package orchestrator

import (
	"context"
	"encoding/base64"
	"errors"
	"path/filepath"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

// Only explicitly selected runs participate. Definition snapshots are checked
// without collection or execution, before the coherent database read snapshot.
func (o *Orchestrator) GetCoverage(ctx context.Context, workspace, id string, revision int64, runIDs []string) (contracts.CoverageMatrix, error) {
	if _, err := o.Workspace(ctx, workspace); err != nil {
		return contracts.CoverageMatrix{}, err
	}
	if revision < 0 {
		return contracts.CoverageMatrix{}, errors.New("COVERAGE_REVISION_INVALID")
	}
	selected, err := o.coverageRevision(ctx, workspace, id, revision)
	if err != nil {
		return contracts.CoverageMatrix{}, err
	}
	ids, seen := append([]string{}, runIDs...), map[string]bool{}
	for _, run := range ids {
		if strings.TrimSpace(run) == "" || seen[run] {
			return contracts.CoverageMatrix{}, errors.New("COVERAGE_RUN_SELECTION_INVALID")
		}
		seen[run] = true
	}
	sort.Strings(ids)
	definitions := map[string]coverageFrozenDefinition{}
	for _, cell := range selected.Cells {
		for _, binding := range cell.Bindings {
			if _, exists := definitions[binding.DefinitionHash]; !exists {
				frozen, err := o.coverageDefinition(ctx, workspace, binding.DefinitionHash)
				if err != nil {
					return contracts.CoverageMatrix{}, err
				}
				definitions[binding.DefinitionHash] = frozen
			}
		}
	}
	value, _, err := o.Store.Snapshot(ctx, func(ctx context.Context) (any, error) {
		frozen, err := o.coverageRevision(ctx, workspace, id, selected.Revision)
		if err != nil {
			return nil, err
		}
		runs := []coverageRun{}
		for _, id := range ids {
			run, err := o.coverageRun(ctx, workspace, id)
			if err != nil {
				return nil, err
			}
			runs = append(runs, run)
		}
		if err := o.coverageVerifyLinkedEvidence(ctx, workspace, frozen.Cells, runs); err != nil {
			return nil, err
		}
		matrix := contracts.CoverageMatrix{Revision: frozen, SelectedRunIDs: ids, Rows: []contracts.CoverageRowResult{}}
		for _, cell := range frozen.Cells {
			row := coverageResultRow(cell, frozen.Documents, definitions, runs)
			matrix.Rows = append(matrix.Rows, row)
			coverageCount(&matrix.Counts, row.Verdict)
		}
		return matrix, nil
	})
	if err != nil {
		return contracts.CoverageMatrix{}, err
	}
	return value.(contracts.CoverageMatrix), nil
}

type coverageRun struct {
	run       contracts.Run
	plan      RunPlan
	attempts  []contracts.Attempt
	evidence  map[string]contracts.EvidenceItem
	snapshots []contracts.ReportDeviceSnapshot
	issue     string
}

func (o *Orchestrator) coverageRun(ctx context.Context, workspace, id string) (coverageRun, error) {
	value := coverageRun{attempts: []contracts.Attempt{}, evidence: map[string]contracts.EvidenceItem{}}
	if _, err := o.Store.GetInWorkspace(ctx, "run", id, workspace, &value.run); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return value, errors.New("COVERAGE_RUN_SCOPE_INVALID")
		}
		return value, err
	}
	run := value.run
	if run.WorkspaceID != workspace || run.RunID != id {
		return value, errors.New("COVERAGE_RUN_SCOPE_INVALID")
	}
	for _, attemptID := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := o.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &attempt); err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				return value, err
			}
			value.issue = "COVERAGE_ATTEMPT_UNAVAILABLE"
			continue
		}
		assignment, assigned := assignmentFor(run, attempt.CellID)
		if attempt.AttemptID != attemptID || attempt.RunID != id || !contains(run.DeviceIDs, attempt.DeviceID) || !assigned || assignment.DeviceID != attempt.DeviceID || assignment.AssignmentRevision != attempt.AssignmentRevision || !contains(assignment.AttemptIDs, attemptID) {
			value.issue = "COVERAGE_ATTEMPT_IDENTITY_MISMATCH"
		}
		value.attempts = append(value.attempts, attempt)
	}
	_, planErr := o.Store.GetInWorkspace(ctx, "run_plan", id, workspace, &value.plan)
	if planErr != nil && !errors.Is(planErr, store.ErrNotFound) {
		return value, planErr
	}
	if planErr != nil || !coveragePlanMatches(run, value.plan) {
		value.issue = "COVERAGE_RUN_PLAN_UNAVAILABLE"
	}
	if run.SealedAt == "" {
		value.issue = "COVERAGE_RUN_UNSEALED"
		return value, nil
	}
	var envelope map[string]any
	if _, err := o.Store.GetInWorkspace(ctx, "report", id, workspace, &envelope); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return value, err
		}
		value.issue = "COVERAGE_REPORT_UNAVAILABLE"
		return value, nil
	}
	if _, err := verifiedReport(workspace, id, envelope); err != nil {
		value.issue = "COVERAGE_REPORT_INVALID"
		return value, nil
	}
	encoded, _ := envelope["sealedPayloadBase64"].(string)
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	var report struct {
		WorkspaceID      string                           `json:"workspaceId"`
		Run              contracts.Run                    `json:"run"`
		SealedAt         string                           `json:"sealedAt"`
		Attempts         []contracts.Attempt              `json:"attempts"`
		ExecutionPlan    RunPlan                          `json:"executionPlan"`
		EvidenceManifest []contracts.EvidenceItem         `json:"evidenceManifest"`
		DeviceSnapshots  []contracts.ReportDeviceSnapshot `json:"deviceSnapshots"`
		EvidenceIssues   []struct {
			EvidenceID string `json:"evidenceId"`
			Required   bool   `json:"required"`
		} `json:"evidenceIssues"`
	}
	if err != nil || contracts.DecodeJSON(raw, &report) != nil || report.WorkspaceID != workspace || report.SealedAt != run.SealedAt || !sameReportJSON(report.Run, run) || !coveragePlanMatches(run, report.ExecutionPlan) {
		value.issue = "COVERAGE_REPORT_INVALID"
		return value, nil
	}
	// The original hash-verified report is authoritative for sealed facts. A
	// current Device or a later reconciliation cannot rewrite this result.
	value.plan, value.attempts, value.snapshots = report.ExecutionPlan, report.Attempts, report.DeviceSnapshots
	value.issue = ""
	if len(report.Attempts) != len(run.AttemptIDs) {
		value.issue = "COVERAGE_REPORT_INVALID"
	}
	seen := map[string]bool{}
	for _, attempt := range report.Attempts {
		if seen[attempt.AttemptID] || !contains(run.AttemptIDs, attempt.AttemptID) || attempt.RunID != id || !contains(run.DeviceIDs, attempt.DeviceID) || contracts.Validate("Attempt", attempt) != nil {
			value.issue = "COVERAGE_REPORT_INVALID"
		}
		seen[attempt.AttemptID] = true
	}
	for _, evidence := range report.EvidenceManifest {
		if evidence.WorkspaceID != workspace || evidence.EvidenceID == "" {
			value.issue = "COVERAGE_REPORT_INVALID"
			continue
		}
		if _, exists := value.evidence[evidence.EvidenceID]; exists {
			value.issue = "COVERAGE_REPORT_INVALID"
		}
		value.evidence[evidence.EvidenceID] = evidence
	}
	for _, issue := range report.EvidenceIssues {
		if issue.Required {
			delete(value.evidence, issue.EvidenceID)
		}
	}
	sort.SliceStable(value.attempts, func(i, j int) bool {
		a, b := value.attempts[i], value.attempts[j]
		if a.Index != b.Index {
			return a.Index < b.Index
		}
		return a.AttemptID < b.AttemptID
	})
	return value, nil
}

func coveragePlanMatches(run contracts.Run, plan RunPlan) bool {
	return plan.RunID == run.RunID && plan.WorkspaceID == run.WorkspaceID && plan.DefinitionHash == run.DefinitionHash && plan.Hash != "" && plan.Hash == runPlanHash(plan) && sameVerificationSnapshot(plan.CoverageTargets, run.CoverageTargets) && validateRunAssignments(run, plan) == nil
}

func coverageBindingResults(cell contracts.CoverageCell, binding contracts.CoverageBinding, test workersup.ManifestTest, runs []coverageRun) []contracts.CoverageRunResult {
	results := []contracts.CoverageRunResult{}
	for _, run := range runs {
		if run.run.DefinitionHash != binding.DefinitionHash {
			continue
		}
		matching := map[string]bool{}
		inapplicable := false
		for _, planned := range run.plan.Cells {
			if planned.TestID == binding.TestID && planned.Platform == cell.Platform {
				if planned.Applicable && testApplies(test, contracts.Device{Platform: planned.Platform, Kind: planned.RuntimeKind}) {
					matching[planned.CellID] = true
				} else {
					inapplicable = true
				}
			}
		}
		if len(matching) == 0 {
			if run.issue != "" && !coveragePlanMatches(run.run, run.plan) {
				results = append(results, coverageEmptyRunResult(binding, run.run.RunID, "unknown", run.issue))
			} else if inapplicable {
				results = append(results, coverageEmptyRunResult(binding, run.run.RunID, "not_applicable", "Selected run targets are inapplicable to this binding."))
			}
			continue
		}
		for _, cellID := range coverageSortedKeys(matching) {
			found := false
			for _, attempt := range run.attempts {
				if attempt.TestID != binding.TestID || attempt.CellID != cellID {
					continue
				}
				found = true
				results = append(results, coverageAttemptResult(cell, binding, test, run, attempt))
			}
			if !found {
				verdict, reason := "not_run", "No matching attempt was recorded for the selected run target."
				if run.issue != "" && run.issue != "COVERAGE_RUN_UNSEALED" {
					verdict, reason = "unknown", run.issue
				}
				results = append(results, coverageEmptyRunResult(binding, run.run.RunID, verdict, reason))
			}
		}
	}
	return results
}

// Verify only selected linked checks, once per evidence ID. The immutable
// report supplies original identity; Verify supplies current object integrity.
// An expired or missing object never inherits its old "available" flag.
func (o *Orchestrator) coverageVerifyLinkedEvidence(ctx context.Context, workspace string, cells []contracts.CoverageCell, runs []coverageRun) error {
	verified, checked := map[string]contracts.EvidenceItem{}, map[string]bool{}
	for index := range runs {
		run := &runs[index]
		wanted := map[string]bool{}
		for _, cell := range cells {
			for _, binding := range cell.Bindings {
				if binding.DefinitionHash != run.run.DefinitionHash {
					continue
				}
				for _, attempt := range run.attempts {
					if attempt.TestID != binding.TestID {
						continue
					}
					for _, check := range attempt.Checks {
						if contains(binding.ObligationIDs, check.ObligationID) {
							for _, ref := range check.EvidenceRefs {
								wanted[ref] = true
							}
						}
					}
				}
			}
		}
		for _, ref := range coverageSortedKeys(wanted) {
			original, exists := run.evidence[ref]
			if !exists {
				continue
			}
			if !checked[ref] {
				item, err := o.Evidence.Verify(ctx, ref, workspace)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				checked[ref] = true
				if err == nil {
					verified[ref] = item
				}
			}
			actual, available := verified[ref]
			if !available || actual.EvidenceID != original.EvidenceID || actual.WorkspaceID != workspace || actual.Hash != original.Hash || actual.Size != original.Size || actual.Kind != original.Kind || actual.Truncated || actual.Availability != "available" {
				delete(run.evidence, ref)
			}
		}
	}
	return nil
}

func coverageEmptyRunResult(binding contracts.CoverageBinding, run, verdict, reason string) contracts.CoverageRunResult {
	return contracts.CoverageRunResult{DefinitionHash: binding.DefinitionHash, TestID: binding.TestID, RunID: run, Verdict: verdict, Reason: reason, ObligationIDs: append([]string{}, binding.ObligationIDs...), EvidenceRefs: []string{}}
}

func coverageAttemptResult(cell contracts.CoverageCell, binding contracts.CoverageBinding, test workersup.ManifestTest, run coverageRun, attempt contracts.Attempt) contracts.CoverageRunResult {
	result := coverageEmptyRunResult(binding, run.run.RunID, "unknown", "COVERAGE_ATTEMPT_INCOMPLETE")
	result.AttemptID = attempt.AttemptID
	refs := map[string]bool{}
	for _, check := range attempt.Checks {
		if contains(binding.ObligationIDs, check.ObligationID) {
			for _, ref := range check.EvidenceRefs {
				if strings.TrimSpace(ref) != "" {
					refs[ref] = true
				}
			}
		}
	}
	result.EvidenceRefs = coverageSortedKeys(refs)
	if run.issue != "" {
		result.Reason = run.issue
		return result
	}
	if run.run.SealedAt == "" || attempt.SealedAt == "" || attempt.DefinitionHash != binding.DefinitionHash || attempt.RunID != run.run.RunID || attempt.TestID != binding.TestID {
		return result
	}
	deviceProof := false
	for _, snapshot := range run.snapshots {
		d := snapshot.Device
		if snapshot.Phase == "attempt_start" && snapshot.AttemptID == attempt.AttemptID && snapshot.CapturedAt != "" && d.DeviceID == attempt.DeviceID && d.Platform == cell.Platform && d.HoldID == attempt.HoldID && d.Epoch == attempt.EpochAtStart && d.SessionID == attempt.SessionIDAtStart && attempt.HoldID != "" && attempt.EpochAtStart != "" && attempt.SessionIDAtStart != "" {
			deviceProof = true
		}
	}
	if !deviceProof {
		result.Reason = "COVERAGE_DEVICE_PROOF_UNAVAILABLE"
		return result
	}
	declared, err := obligations(test)
	if err != nil {
		result.Reason = "COVERAGE_OBLIGATION_MISMATCH"
		return result
	}
	failed, unknown := false, false
	reasons := map[string]bool{}
	for _, id := range binding.ObligationIDs {
		var obligation *contracts.Obligation
		for index := range declared {
			if declared[index].ObligationID == id && declared[index].Required {
				obligation = &declared[index]
			}
		}
		var actual *contracts.CheckResult
		duplicate := false
		for index := range attempt.Checks {
			if attempt.Checks[index].ObligationID == id {
				duplicate = actual != nil
				actual = &attempt.Checks[index]
			}
		}
		if obligation == nil || actual == nil || duplicate || !actual.Required || actual.Source != obligation.Source || actual.AfterUnknownInput || contracts.Validate("CheckResult", *actual) != nil {
			unknown, reasons["COVERAGE_LINKED_CHECK_UNVERIFIED"] = true, true
			continue
		}
		strengthMatches := actual.SourceStrength == obligation.SourceStrength || actual.Source == "network" && obligation.SourceStrength == "route-only" && actual.SourceStrength == "target-app"
		if !strengthMatches || actual.Assertion == nil || actual.Assertion.State != "available" || len(actual.EvidenceRefs) == 0 {
			unknown, reasons["COVERAGE_LINKED_CHECK_UNVERIFIED"] = true, true
			continue
		}
		complete := true
		for _, ref := range actual.EvidenceRefs {
			item, exists := run.evidence[ref]
			if !exists || item.Availability != "available" || item.Truncated || item.Hash == "" {
				complete = false
			}
		}
		if !complete {
			unknown, reasons["COVERAGE_LINKED_EVIDENCE_UNAVAILABLE"] = true, true
			continue
		}
		switch actual.Status {
		case "fail":
			failed, reasons["COVERAGE_LINKED_CHECK_FAILED"] = true, true
		case "pass":
		default:
			unknown, reasons["COVERAGE_LINKED_CHECK_UNVERIFIED"] = true, true
		}
	}
	if failed {
		result.Verdict, result.Reason = "failed", strings.Join(coverageSortedKeys(reasons), "; ")
		return result
	}
	if unknown {
		result.Reason = strings.Join(coverageSortedKeys(reasons), "; ")
		return result
	}
	if attempt.Lifecycle != "completed" || !attempt.EvidenceComplete || attempt.Verdict.Headline != "pass" || attempt.Verdict.ExitCode != 0 || Verdict(attempt).Headline != "pass" || runCleanupUnresolvedForDevice(run.run.Cleanup, attempt.DeviceID) || runCleanupUnresolved(attempt.Cleanup) {
		result.Reason = "COVERAGE_ATTEMPT_VERDICT_OR_CLEANUP_INCOMPLETE"
		return result
	}
	result.Verdict, result.Reason = "passed", "All linked required obligations have sealed passing checks and complete evidence."
	return result
}

func coverageResultRow(cell contracts.CoverageCell, documents []contracts.CoverageDocument, definitions map[string]coverageFrozenDefinition, runs []coverageRun) contracts.CoverageRowResult {
	row := contracts.CoverageRowResult{Cell: cell, Verdict: "not_run", Reason: "No matching attempts were explicitly selected.", Results: []contracts.CoverageRunResult{}}
	applicable := 0
	states := []string{}
	for _, binding := range cell.Bindings {
		test, applies, issue := coverageBindingTest(cell, binding, definitions[binding.DefinitionHash])
		if issue != "" {
			row.Verdict, row.Reason = "conflict", issue
			continue
		}
		if !applies {
			continue
		}
		applicable++
		results := coverageBindingResults(cell, binding, test, runs)
		row.Results = append(row.Results, results...)
		state := "passed"
		actual := 0
		for _, result := range results {
			if result.Verdict == "not_applicable" {
				continue
			}
			actual++
			if coverageVerdictRank(result.Verdict) > coverageVerdictRank(state) {
				state = result.Verdict
			}
		}
		if actual == 0 {
			state = "not_run"
		}
		states = append(states, state)
	}
	if row.Verdict != "conflict" && applicable > 0 {
		row.Verdict = "passed"
		for _, state := range states {
			if coverageVerdictRank(state) > coverageVerdictRank(row.Verdict) {
				row.Verdict = state
			}
		}
		row.Reason = "Result includes every matching selected attempt; all applicable bindings are required."
	}
	if row.Verdict != "conflict" && applicable == 0 {
		row.Verdict, row.Reason = "pending", "No applicable frozen binding maps this requirement/platform cell."
		if len(cell.StaticProofs) > 0 && coverageStaticRecorded(cell, documents) {
			row.Verdict, row.Reason = "static_recorded", "Declared static result artifacts were read and hashed; this is not device coverage."
		}
	}
	switch {
	case cell.Retired:
		row.Verdict, row.Reason = "retired", "Cell was removed from the author source; its previous mapping and source context are retained."
	case cell.Readiness == "conflict" || cell.Readiness == "pending" || cell.Readiness == "not_applicable":
		row.Verdict, row.Reason = cell.Readiness, cell.Reason
	case strings.TrimSpace(cell.Expected) == "":
		row.Verdict, row.Reason = "pending", "An explicit expected result is required."
	}
	return row
}

func coverageStaticRecorded(cell contracts.CoverageCell, documents []contracts.CoverageDocument) bool {
	for _, proof := range cell.StaticProofs {
		found := false
		for _, document := range documents {
			if document.Path == filepath.ToSlash(proof.Path) && document.Sha256 == proof.Sha256 {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func coverageVerdictRank(verdict string) int {
	switch verdict {
	case "failed":
		return 4
	case "unknown":
		return 3
	case "not_run":
		return 2
	case "passed":
		return 1
	}
	return 0
}

func coverageSortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func coverageCount(counts *contracts.CoverageCounts, verdict string) {
	counts.Total++
	switch verdict {
	case "passed":
		counts.Passed++
	case "failed":
		counts.Failed++
	case "unknown":
		counts.Unknown++
	case "not_run":
		counts.NotRun++
	case "pending":
		counts.Pending++
	case "conflict":
		counts.Conflict++
	case "not_applicable":
		counts.NotApplicable++
	case "static_recorded":
		counts.StaticRecorded++
	case "retired":
		counts.Retired++
	}
}
