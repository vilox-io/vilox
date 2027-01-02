package rundir

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
)

// An archive may be imported. Resolve its references inside the selected
// attempt, including through symlinks, and order concurrent completions by step.
func OpenAttempt(run *Run, cell CellResult) (*os.Root, error) {
	return openAttempt(run.Root(), run.ID(), cell)
}

func openAttempt(workspace, runID string, cell CellResult) (*os.Root, error) {
	if !fs.ValidPath(cell.CaseID) || cell.CaseID == "." || filepath.Base(cell.DeviceID) != cell.DeviceID || cell.DeviceID == ".." || cell.DeviceID == "." || cell.DeviceID == "" || cell.Attempt < 1 {
		return nil, errors.New("RUN_ATTEMPT_INVALID")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	// A workspace-relative link could otherwise substitute another run or
	// another device's attempt while still resolving inside this workspace.
	name := filepath.Join("runs", runID, AttemptPath(cell.CaseID, cell.DeviceID, cell.Attempt))
	for part := name; part != "."; part = filepath.Dir(part) {
		info, err := root.Lstat(part)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errors.New("RUN_ATTEMPT_INVALID")
		}
	}
	return root.OpenRoot(name)
}

func ReadAttemptSteps(run *Run, cell CellResult) ([]Step, error) {
	root, err := OpenAttempt(run, cell)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return AttemptSteps(root, cell.Attempt)
}

// AttemptSteps filters legacy first-attempt entries and orders concurrent completions.
func AttemptSteps(root *os.Root, attempt int) ([]Step, error) {
	if info, err := root.Lstat("steps.jsonl"); err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("RUN_ATTEMPT_INVALID")
	}
	raw, err := root.ReadFile("steps.jsonl")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	steps, err := decodeSteps(raw)
	if err != nil {
		return nil, err
	}
	steps = slices.DeleteFunc(steps, func(step Step) bool {
		return step.Attempt != attempt && !(step.Attempt == 0 && attempt == 1)
	})
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].Index < steps[j].Index })
	return steps, nil
}

func decodeSteps(raw []byte) ([]Step, error) {
	steps := []Step{}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var step Step
		if err := json.Unmarshal(line, &step); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, nil
}
