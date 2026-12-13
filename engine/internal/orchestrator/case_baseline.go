package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func (o *Orchestrator) SaveCaseBaseline(ctx context.Context, workspace, original, runID, cellID string, attempt, stepIndex int) (string, error) {
	if stepIndex < 0 {
		return "", errors.New("CASE_BASELINE_STEP_INVALID")
	}
	w, root, err := o.caseRoot(ctx, workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	casePath, err := NormalizeCasePath(w.Root, original)
	if err != nil {
		return "", err
	}
	if _, err := root.Stat(filepath.FromSlash(casePath)); err != nil {
		return "", err
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return "", err
	}
	cell, err := selectAttempt(run, cellID, attempt)
	if err != nil {
		return "", err
	}
	if cell.CasePath != casePath {
		return "", errors.New("CASE_BASELINE_CASE_MISMATCH")
	}
	cellDir := filepath.Join(run.Dir(), rundir.AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt))
	steps, err := readSteps(filepath.Join(cellDir, "steps.jsonl"))
	if err != nil {
		return "", err
	}
	var selected *rundir.Step
	for index := range steps {
		if steps[index].Attempt == cell.Attempt && steps[index].Index == stepIndex {
			selected = &steps[index]
			break
		}
	}
	if selected == nil {
		return "", errors.New("CASE_BASELINE_STEP_NOT_FOUND")
	}
	screenshot := selected.Screenshot
	if screenshot == "" {
		return "", errors.New("CASE_BASELINE_SCREENSHOT_INVALID")
	}
	clean := filepath.Clean(filepath.FromSlash(screenshot))
	if filepath.Join(run.Dir(), clean) != filepath.Join(cellDir, fmt.Sprintf("step-%03d.jpg", stepIndex)) {
		return "", errors.New("CASE_BASELINE_SCREENSHOT_INVALID")
	}
	data, err := os.ReadFile(filepath.Join(run.Dir(), clean))
	if err != nil {
		return "", err
	}
	name := ""
	if selected.Assertion != nil && selected.Assertion.Kind == "visual" {
		name = path.Base(strings.TrimSpace(selected.Assertion.Expected))
	}
	if name == "" || name == "." || name == ".." || name == "/" {
		name = strings.TrimSuffix(path.Base(casePath), ".vilox.ts") + fmt.Sprintf("-step-%03d", selected.Index)
	}
	if path.Ext(name) == "" {
		name += ".jpg"
	}
	relative := path.Join(path.Dir(casePath), "__baselines__", name)
	if err := writeCaseFile(root, relative, data); err != nil {
		return "", err
	}
	return relative, nil
}
