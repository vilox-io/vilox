package rundir

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/redact"
)

var reportCode = regexp.MustCompile("^[A-Z][A-Z0-9_]{0,95}$")

func ReportCode(reason string) string {
	if reason == "" {
		return ""
	}
	code := errs.CodeOf(errors.New(reason))
	if !reportCode.MatchString(code) {
		return "UNCLASSIFIED"
	}
	return code
}

// Evidence errors can contain local paths and native exception text. Expose
// only fixed causes and artifact kinds, including for earlier step archives.
func (step Step) EvidenceGap(missing []string) *contracts.StepEvidenceGap {
	if step.Index < 1 || (step.EvidenceError == "" && len(missing) == 0) {
		return nil
	}
	code := "EVIDENCE_FILE_UNAVAILABLE"
	if step.EvidenceError != "" {
		code = ReportCode(step.EvidenceError)
		switch code {
		case "OBSERVATION_TREE_UNAVAILABLE", "NATIVE_OBSERVATION_TRANSPORT_FAILED",
			"NATIVE_OBSERVATION_CAPTURE_FAILED", "NATIVE_OBSERVATION_BUSY", "RUNNER_RECOVERY_UNSUPPORTED":
		default:
			code = "STEP_EVIDENCE_INCOMPLETE"
		}
		if step.Screenshot == "" {
			missing = append(missing, "screenshot")
		}
		if step.Tree == "" {
			missing = append(missing, "tree")
		}
	}
	if missing == nil {
		missing = []string{}
	}
	return &contracts.StepEvidenceGap{Step: int64(step.Index), Code: code, Missing: missing}
}

// Report projects a terminal selection. It exposes references within the
// selected attempt, never a filesystem root, assertion body or a file handle.
func Report(ctx context.Context, run *Run, record Record, results []CellResult) (contracts.RunReport, error) {
	out := contracts.RunReport{Version: 1, RunID: record.RunID, SourceRunID: record.SourceRunID, Cells: []contracts.ReportCell{}}
	apps := record.CaseAppIDs()
	platforms := map[string]string{}
	if record.Snapshot != nil {
		for _, d := range record.Snapshot.Devices {
			platforms[d.DeviceID] = d.Platform
		}
	}
	attempts := map[CellRef][]CellResult{}
	for _, item := range results {
		if item.Attempt < 1 {
			continue
		}
		key := CellRef{CaseID: item.CaseID, DeviceID: item.DeviceID}
		attempts[key] = append(attempts[key], item)
	}
	for _, cell := range Matrix(record, results) {
		if err := ctx.Err(); err != nil {
			return contracts.RunReport{}, err
		}
		id := CellRef{CaseID: cell.CaseID, DeviceID: cell.DeviceID}
		item := contracts.ReportCell{
			CaseID: redact.RedactText(cell.CaseID), TestID: redact.RedactText(cell.TestID), AppID: redact.RedactText(apps[cell.CaseID]),
			Title: redact.RedactText(cell.Title), DeviceID: redact.RedactText(cell.DeviceID), Platform: platforms[cell.DeviceID],
			Status: cell.Status, ErrorCode: ReportCode(cell.Reason), Attempts: []contracts.ReportAttempt{},
			EvidenceIncomplete: cell.EvidenceIncomplete || record.ArchiveError != "",
		}
		for _, issue := range record.CleanupErrors {
			if issue.DeviceID == "" || issue.DeviceID == cell.DeviceID {
				item.CleanupErrors = append(item.CleanupErrors, ReportCode(issue.Code))
			}
		}
		rows := attempts[id]
		slices.SortFunc(rows, func(a, b CellResult) int { return a.Attempt - b.Attempt })
		for _, attempt := range rows {
			if err := ctx.Err(); err != nil {
				return contracts.RunReport{}, err
			}
			details := reportAttempt(run.Root(), run.ID(), attempt)
			item.Attempts = append(item.Attempts, details)
			item.DurationMs += details.DurationMs
			item.EvidenceIncomplete = item.EvidenceIncomplete || details.EvidenceIncomplete
		}
		if cell.Status == StatusPassed && len(rows) != max(1, record.Repeat) {
			item.EvidenceIncomplete = true
		}
		out.Cells = append(out.Cells, item)
	}
	return out, nil
}

func reportAttempt(workspace, runID string, cell CellResult) contracts.ReportAttempt {
	out := contracts.ReportAttempt{
		Attempt: int64(cell.Attempt), Status: cell.Status, DurationMs: cell.DurationMs, ErrorCode: ReportCode(cell.Reason),
		EvidenceIncomplete: cell.EvidenceIncomplete, Evidence: []string{},
	}
	// A queue decision or an interruption before the first operation
	// legitimately has no trace. Empty directories do not travel in bundles.
	requiresTrace := cell.Status == StatusPassed || cell.FailedStep > 0
	dir, err := openAttempt(workspace, runID, cell)
	if err != nil {
		out.EvidenceIncomplete = out.EvidenceIncomplete || requiresTrace || !errors.Is(err, os.ErrNotExist)
		return out
	}
	defer dir.Close()
	steps, err := AttemptSteps(dir, cell.Attempt)
	if err != nil || len(steps) == 0 && requiresTrace {
		out.EvidenceIncomplete = true
	}
	if cell.FailedStep > len(steps) {
		out.EvidenceIncomplete = true
	}
	// Consumers receive relative names only. They must still request evidence
	// through the authorized host, even when a local file happens to exist.
	ref := func(name string) bool {
		info, err := dir.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
		out.Evidence = append(out.Evidence, name)
		return true
	}
	if len(steps) > 0 {
		ref("steps.jsonl")
	}
	ref("flows.jsonl")
	attemptDir := AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)
	base := filepath.ToSlash(attemptDir) + "/"
	for i, step := range steps {
		if i+1 != step.Index || step.Action == "" || !Terminal(step.Status) {
			out.EvidenceIncomplete = true
		}
		var missing []string
		if step.Screenshot != "" {
			name := strings.TrimPrefix(step.Screenshot, base)
			if (name != fmt.Sprintf("step-%03d.png", step.Index) && name != fmt.Sprintf("step-%03d.jpg", step.Index)) || !ref(name) {
				missing = append(missing, "screenshot")
			}
		}
		if step.Tree != "" {
			name := strings.TrimPrefix(step.Tree, base)
			if name != fmt.Sprintf("tree-%03d.json", step.Index) || !ref(name) {
				missing = append(missing, "tree")
			}
		}
		if step.Review != nil && step.Review.ReferenceImage != "" {
			name := fmt.Sprintf("reference-%03d.png", step.Index)
			expected := filepath.Join(attemptDir, name)
			if step.Review.ReferenceImage != expected || !ref(name) {
				missing = append(missing, "referenceImage")
			}
		}
		if gap := step.EvidenceGap(missing); gap != nil {
			out.EvidenceIncomplete = true
			out.EvidenceGaps = append(out.EvidenceGaps, *gap)
		}
	}
	return out
}
