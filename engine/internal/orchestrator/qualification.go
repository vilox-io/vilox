package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func (o *Orchestrator) QualifyCase(ctx context.Context, workspace string, input contracts.CaseQualification) (string, error) {
	if len(input.DeviceIDs) == 0 {
		return "", errors.New("CASE_QUALIFY_DEVICES_REQUIRED")
	}
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	name, err := NormalizeCasePath(w.Root, input.Path)
	if err != nil {
		return "", err
	}
	if _, err := root.Stat(filepath.FromSlash(name)); err != nil {
		return "", err
	}
	return o.StartFiles(ctx, workspace, RunRequest{
		AppID: input.AppID, App: input.App, Confirmation: input.Confirmation,
		Project: input.Project, Scene: input.Scene,
		Cases:     []string{filepath.Join(w.Root, filepath.FromSlash(name))},
		DeviceIDs: input.DeviceIDs, RequireDevicesIdle: input.RequireDevicesIdle,
		Kind: "qualify", Repeat: qualificationRepeat,
	})
}

const qualificationRepeat = 2

type qualificationCellKey struct {
	caseID   string
	deviceID string
}

type qualificationAttemptKey struct {
	qualificationCellKey
	attempt int
}

type qualificationResultFile struct {
	RunID              string                       `json:"runId"`
	Status             string                       `json:"status"`
	CleanupErrors      []json.RawMessage            `json:"cleanupErrors"`
	EvidenceIncomplete bool                         `json:"evidenceIncomplete"`
	Cells              []qualificationAttemptResult `json:"cells"`
	Running            []json.RawMessage            `json:"running"`
}

type qualificationAttemptResult struct {
	CaseID             string               `json:"caseId"`
	DeviceID           string               `json:"deviceId"`
	Attempt            *int                 `json:"attempt"`
	Status             string               `json:"status"`
	EvidenceIncomplete bool                 `json:"evidenceIncomplete"`
	AITiming           *qualificationTiming `json:"aiTiming"`
}

type qualificationTiming struct {
	Requests   *int64 `json:"requests"`
	Failures   *int64 `json:"failures"`
	DurationMs *int64 `json:"durationMs"`
}

func (timing *qualificationTiming) zero() bool {
	return timing != nil &&
		timing.Requests != nil && *timing.Requests == 0 &&
		timing.Failures != nil && *timing.Failures == 0 &&
		timing.DurationMs != nil && *timing.DurationMs == 0
}

type qualificationAssertion struct {
	ModelJudged  *bool   `json:"modelJudged"`
	Kind         string  `json:"kind"`
	RejectedStep int     `json:"rejectedStep"`
	Expected     *string `json:"expected"`
	Actual       *string `json:"actual"`
}

type qualificationStep struct {
	Index         int                     `json:"index"`
	Attempt       int                     `json:"attempt"`
	Action        string                  `json:"action"`
	Status        string                  `json:"status"`
	Screenshot    string                  `json:"screenshot"`
	Tree          string                  `json:"tree"`
	EvidenceError string                  `json:"evidenceError"`
	Assertion     *qualificationAssertion `json:"assertion"`
}

func qualificationRunComplete(run *rundir.Run, summary rundir.Summary) bool {
	record := run.Record()
	plan := run.Plan()
	if summary.RunID != run.ID() || record.RunID != run.ID() ||
		summary.Kind != "qualify" || record.Kind != "qualify" ||
		summary.Status != rundir.StatusPassed || record.Status != rundir.StatusPassed ||
		summary.EvidenceIncomplete || record.EvidenceIncomplete ||
		len(summary.CleanupErrors) != 0 || len(record.CleanupErrors) != 0 ||
		plan.Repeat != qualificationRepeat || len(plan.Cells) != 0 ||
		len(plan.Cases) == 0 || len(plan.Devices) == 0 {
		return false
	}

	raw, err := os.ReadFile(filepath.Join(run.Dir(), "result.json"))
	if err != nil {
		return false
	}
	var result qualificationResultFile
	if err := json.Unmarshal(raw, &result); err != nil {
		return false
	}
	if result.RunID != run.ID() || result.Status != rundir.StatusPassed || result.EvidenceIncomplete ||
		len(result.CleanupErrors) != 0 || len(result.Running) != 0 {
		return false
	}

	rawAttempts := make(map[qualificationAttemptKey]bool)
	attemptsPerCell := make(map[qualificationCellKey]int)
	for _, cell := range result.Cells {
		if cell.CaseID == "" || cell.DeviceID == "" || cell.Attempt == nil || *cell.Attempt < 1 ||
			cell.Status != rundir.StatusPassed || cell.EvidenceIncomplete || !cell.AITiming.zero() {
			return false
		}
		cellKey := qualificationCellKey{caseID: cell.CaseID, deviceID: cell.DeviceID}
		attemptKey := qualificationAttemptKey{qualificationCellKey: cellKey, attempt: *cell.Attempt}
		if rawAttempts[attemptKey] {
			return false
		}
		rawAttempts[attemptKey] = true
		attemptsPerCell[cellKey]++
	}

	typedResults := run.Results()
	typedAttempts := make(map[qualificationAttemptKey]bool)
	for _, cell := range typedResults {
		if cell.CaseID == "" || cell.DeviceID == "" || cell.Attempt < 1 ||
			cell.Status != rundir.StatusPassed || cell.EvidenceIncomplete {
			return false
		}
		attemptKey := qualificationAttemptKey{
			qualificationCellKey: qualificationCellKey{caseID: cell.CaseID, deviceID: cell.DeviceID},
			attempt:              cell.Attempt,
		}
		if typedAttempts[attemptKey] {
			return false
		}
		typedAttempts[attemptKey] = true
	}
	if len(typedAttempts) != len(rawAttempts) {
		return false
	}
	for attemptKey := range rawAttempts {
		if !typedAttempts[attemptKey] {
			return false
		}
	}

	plannedCells := make(map[qualificationCellKey]bool)
	for _, item := range plan.Cases {
		for _, deviceID := range plan.Devices {
			cellKey := qualificationCellKey{caseID: item.CaseID, deviceID: deviceID}
			if plannedCells[cellKey] {
				return false
			}
			plannedCells[cellKey] = true
		}
	}
	if len(plannedCells) == 0 || len(attemptsPerCell) != len(plannedCells) {
		return false
	}
	runRoot, err := os.OpenRoot(run.Dir())
	if err != nil {
		return false
	}
	defer runRoot.Close()
	for cellKey := range plannedCells {
		if attemptsPerCell[cellKey] != qualificationRepeat {
			return false
		}
		for attempt := 1; attempt <= qualificationRepeat; attempt++ {
			attemptKey := qualificationAttemptKey{qualificationCellKey: cellKey, attempt: attempt}
			if !rawAttempts[attemptKey] || !typedAttempts[attemptKey] {
				return false
			}
			if !qualificationAttemptComplete(runRoot, cellKey.caseID, cellKey.deviceID, attempt) {
				return false
			}
		}
	}
	return true
}

func modelOperation(operation string) bool {
	return operation == "agent.check" || operation == "vision.ground"
}

func qualificationAttemptComplete(runRoot *os.Root, caseID, deviceID string, attempt int) bool {
	attemptPrefix := filepath.ToSlash(rundir.AttemptPath(caseID, deviceID, attempt))
	steps, ok := readQualificationSteps(runRoot, path.Join(attemptPrefix, "steps.jsonl"))
	if !ok || len(steps) == 0 {
		return false
	}
	// Only an explicit later rejection check can consume a failed step.
	// Each attempt has its own indices and cannot explain another attempt.
	failures := make(map[int]bool)
	hasCheck := false
	for _, step := range steps {
		if step.Attempt != attempt || step.Index < 1 || step.Action == "" || modelOperation(step.Action) || step.EvidenceError != "" {
			return false
		}
		switch step.Status {
		case rundir.StatusFailed:
			failures[step.Index] = true
		case rundir.StatusPassed:
			if step.Assertion == nil {
				if strings.HasPrefix(step.Action, "check.") {
					return false
				}
				continue
			}
			hasCheck = true
		default:
			return false
		}
		if check := step.Assertion; check != nil {
			if check.ModelJudged == nil || *check.ModelJudged ||
				check.Expected == nil || *check.Expected == "" ||
				check.Actual == nil || *check.Actual == "" {
				return false
			}
			if step.Status == rundir.StatusPassed && check.Kind == "rejection" {
				if step.Action != "check.value" || check.RejectedStep >= step.Index || !failures[check.RejectedStep] {
					return false
				}
				delete(failures, check.RejectedStep)
			}
		}
		if !qualificationEvidenceExists(runRoot, attemptPrefix, step.Screenshot) ||
			!qualificationEvidenceExists(runRoot, attemptPrefix, step.Tree) {
			return false
		}
	}
	return hasCheck && len(failures) == 0
}

func readQualificationSteps(root *os.Root, file string) ([]qualificationStep, bool) {
	handle, err := root.Open(file)
	if err != nil {
		return nil, false
	}
	raw, readErr := io.ReadAll(handle)
	closeErr := handle.Close()
	if readErr != nil || closeErr != nil {
		return nil, false
	}
	steps := make([]qualificationStep, 0)
	for _, line := range bytes.Split(raw, []byte("\n")) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &object); err != nil || object == nil {
			return nil, false
		}
		var step qualificationStep
		if err := json.Unmarshal(trimmed, &step); err != nil {
			return nil, false
		}
		steps = append(steps, step)
	}
	return steps, true
}

func qualificationEvidenceExists(root *os.Root, attemptPrefix, recorded string) bool {
	if recorded == "" {
		return false
	}
	clean := filepath.Clean(filepath.FromSlash(recorded))
	if clean == "." || clean == ".." || filepath.IsAbs(clean) ||
		strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return false
	}
	relative, err := filepath.Rel(filepath.Clean(filepath.FromSlash(attemptPrefix)), clean)
	if err != nil || relative == "." || relative == ".." || filepath.IsAbs(relative) ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return false
	}
	name := path.Join(attemptPrefix, filepath.ToSlash(relative))
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return false
	}
	file, err := root.Open(name)
	if err != nil {
		return false
	}
	return file.Close() == nil
}
