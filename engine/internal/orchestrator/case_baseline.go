package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/rundir"
)

func (o *Orchestrator) SaveCaseBaseline(ctx context.Context, workspace, original, runID, cellID string, stepIndex int) (string, error) {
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
	caseID, deviceID := splitCellID(cellID)
	if caseID == "" || deviceID == "" {
		return "", errors.New("RUN_CELL_ID_REQUIRED")
	}
	cellDir := filepath.Join(run.Dir(), filepath.FromSlash(caseID), deviceID)
	steps, err := readSteps(filepath.Join(cellDir, "steps.jsonl"))
	if err != nil {
		return "", err
	}
	var selected *rundir.Step
	for index := range steps {
		if steps[index].Index == stepIndex {
			selected = &steps[index]
			break
		}
	}
	if selected == nil && stepIndex < len(steps) {
		selected = &steps[stepIndex]
	}
	if selected == nil {
		return "", errors.New("CASE_BASELINE_STEP_NOT_FOUND")
	}
	screenshot := selected.Screenshot
	if screenshot == "" {
		screenshot = filepath.ToSlash(filepath.Join(filepath.FromSlash(caseID), deviceID, fmt.Sprintf("step-%03d.jpg", selected.Index)))
	}
	clean := filepath.Clean(filepath.FromSlash(screenshot))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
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
