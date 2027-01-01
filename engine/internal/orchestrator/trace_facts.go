package orchestrator

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/runanalysis"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func triageAttempt(run *rundir.Run, cell rundir.CellResult, compareRunID string) (map[string]any, error) {
	detail, err := newTraceHistory(run).inspectAttempt(run, cell, compareRunID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"summary": detail.Summary, "failedStep": int(detail.FailedStep), "attempt": int(detail.Attempt),
		"evidence": detail.Evidence, "facts": detail.Facts, "comparison": detail.Comparison,
	}, nil
}

// Preserve the raw failed step only for equality checks within this request.
// The public diagnosis contains the bounded facts and the original cell ID.
type inspectedAttempt struct {
	contracts.FailureTriage
	failed *rundir.Step
}

func (h *traceHistory) inspectAttempt(run *rundir.Run, cell rundir.CellResult, compareRunID string) (inspectedAttempt, error) {
	// The matrix selects a trace, but its verdict and gaps span all repetitions.
	if cell.Attempts > 0 {
		attempt, err := run.Attempt(cell.CaseID, cell.DeviceID, cell.Attempt)
		if err != nil {
			return inspectedAttempt{}, err
		}
		// A later clean pass can represent a cell whose earlier attempt
		// has missing evidence. Only the default selection spans attempts.
		if cell.Status == rundir.StatusPassed && cell.EvidenceIncomplete && !attempt.EvidenceIncomplete {
			for _, row := range run.Results() {
				if row.CaseID == cell.CaseID && row.DeviceID == cell.DeviceID && row.EvidenceIncomplete {
					attempt = row
					break
				}
			}
		}
		cell = attempt
	}
	steps, err := rundir.ReadAttemptSteps(run, cell)
	if err != nil {
		return inspectedAttempt{}, err
	}
	root, err := rundir.OpenAttempt(run, cell)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return inspectedAttempt{}, err
	}
	if root != nil {
		defer root.Close()
	}
	dir := rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt)
	relative := func(name string) string {
		if root == nil || !fs.ValidPath(name) {
			return ""
		}
		info, err := root.Stat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return ""
		}
		return filepath.ToSlash(filepath.Join(dir, name))
	}
	evidence := contracts.FailureTriageEvidence{
		Cell: cell.CaseID + "/" + cell.DeviceID, DeviceLog: relative("device.log"),
		DeviceLogStatus: relative("device-log-status.json"), Flows: relative("flows.jsonl"),
	}
	if evidence.DeviceLog == "" {
		evidence.DeviceLog = relative("device.log.gz")
	}
	summary := cell.Reason
	failedStep := -1
	if cell.Status == rundir.StatusUnverified {
		failedStep = 0
		if summary == "" {
			summary = "ASSERTION_UNVERIFIED"
		}
	}
	if summary == "" {
		summary = "no failed step"
	}
	at := -1
	evidenceOnly := cell.EvidenceIncomplete && (cell.Status == rundir.StatusPassed || cell.Status == rundir.StatusSkipped)
	if evidenceOnly {
		summary = "ATTEMPT_EVIDENCE_INCOMPLETE"
	}
	for i, step := range steps {
		if evidenceOnly {
			if step.EvidenceError == "" {
				continue
			}
		} else if cell.FailedStep > 0 {
			if step.Index != cell.FailedStep {
				continue
			}
			failedStep = step.Index
		} else if cell.Status != rundir.StatusUnverified || step.Status != rundir.StatusUnverified {
			continue
		}
		at = i
		detail := strings.TrimSpace(step.Action + " " + step.Target)
		if step.Error != "" {
			if detail != "" {
				detail += ": "
			}
			detail += step.Error
		}
		if detail != "" && !evidenceOnly {
			summary = detail
		}
		evidence.Screenshot = relative(strings.TrimPrefix(step.Screenshot, dir+"/"))
		evidence.Tree = relative(strings.TrimPrefix(step.Tree, dir+"/"))
		if evidence.Screenshot == "" {
			// A model review that compared pixels stores a PNG frame; the
			// conventional names cover archives where the step line recorded
			// no path for either encoding.
			evidence.Screenshot = relative(fmt.Sprintf("step-%03d.jpg", step.Index))
			if evidence.Screenshot == "" {
				evidence.Screenshot = relative(fmt.Sprintf("step-%03d.png", step.Index))
			}
		}
		if evidence.Tree == "" {
			evidence.Tree = relative(fmt.Sprintf("tree-%03d.json", step.Index))
		}
		break
	}
	facts := runanalysis.FailureFacts(run.Record(), cell, steps, at, evidence)
	if at < 0 && (cell.Status == rundir.StatusFailed || cell.Status == rundir.StatusUnstable || cell.Status == rundir.StatusInterrupted) {
		author, err := readTraceAuthor(root, facts.Code)
		if err != nil {
			facts.Gaps = append(facts.Gaps, "AUTHOR_FAILURE_UNREADABLE")
		} else if author != nil {
			evidence.AuthorFailures = relative("failures.json")
			facts.AuthorFailure = author
			facts.NextCheck = "请对照运行时源码检查该阶段抛出异常的条件"
			if author.MessageCode != "" {
				facts.NextCheck = "在运行时源码中查找 " + author.MessageCode + "，核对此次触发条件与前一步证据"
			}
		}
	}
	if fs.ValidPath(cell.CasePath) {
		path := filepath.Join(rundir.InputsDir, "files", cell.CasePath)
		if dir, err := os.OpenRoot(run.Dir()); err == nil {
			if info, err := dir.Stat(path); err == nil && info.Mode().IsRegular() {
				facts.Source = filepath.ToSlash(path)
			}
			dir.Close()
		}
	}
	detail := inspectedAttempt{FailureTriage: contracts.FailureTriage{
		Summary: summary, FailedStep: int64(failedStep), Attempt: int64(cell.Attempt), Evidence: evidence,
		Facts: facts, Comparison: h.compareTrace(run, cell, steps, compareRunID),
	}}
	if at >= 0 && !evidenceOnly {
		detail.failed = &steps[at]
	}
	return detail, nil
}
