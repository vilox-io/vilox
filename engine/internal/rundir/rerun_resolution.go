package rundir

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	RerunResolutionPassed = StatusPassed
	RerunResolutionFailed = StatusFailed
)

// RerunResolution is the display-only outcome of one failed original run after
// applying finished descendant reruns to the original case × device slots.
type RerunResolution struct {
	OriginalFailures  int    `json:"originalFailures"`
	RecoveredFailures int    `json:"recoveredFailures"`
	Status            string `json:"status"`
}

type rerunArchive struct {
	record      Record
	cells       []CellResult
	runOK       bool
	resultRead  bool
	resultValid bool
}

type rerunSlotState struct {
	status      string
	attempt     int
	finishedAt  time.Time
	finishedRun string
}

type rerunResultScope struct {
	archive rerunArchive
	slots   map[CellRef]bool
}

type rerunEdge struct {
	parent string
	child  string
}

// ApplyRerunResolutions adds display-only rerun outcomes to the original runs
// present in summaries. It reads only the archives belonging to each rerun
// tree and never changes the run's or child's own status.
func ApplyRerunResolutions(workspaceRoot string, summaries []Summary) {
	if len(summaries) == 0 {
		return
	}
	runsRoot := filepath.Join(workspaceRoot, "runs")
	children := map[string][]string{}
	records := map[string]rerunArchive{}
	record := func(runID string) (rerunArchive, bool) {
		if value, exists := records[runID]; exists {
			return value, value.runOK
		}
		value := readRerunRecord(runsRoot, runID)
		records[runID] = value
		return value, value.runOK
	}
	archive := func(runID string) (rerunArchive, bool) {
		value, ok := record(runID)
		if !ok || !Terminal(value.record.Status) {
			return value, false
		}
		if value.resultRead {
			return value, value.resultValid
		}
		value = readRerunResult(runsRoot, value)
		records[runID] = value
		return value, value.resultValid
	}

	for i := range summaries {
		parent := summaries[i].RerunOf
		if parent == "" || validRunID(parent) != nil || validRunID(summaries[i].RunID) != nil {
			continue
		}
		children[parent] = append(children[parent], summaries[i].RunID)
	}

	for i := range summaries {
		if summaries[i].RerunOf != "" || summaries[i].Status != StatusFailed {
			continue
		}
		if len(children[summaries[i].RunID]) == 0 {
			continue
		}
		root, ok := archive(summaries[i].RunID)
		if !ok {
			continue
		}
		originalFailures := failedOriginalSlots(root)
		if len(originalFailures) == 0 {
			continue
		}

		type pendingRerun struct {
			id     string
			parent string
			slots  map[CellRef]bool
		}
		pending := []pendingRerun{}
		rootSlots := map[CellRef]bool{}
		for cell := range originalFailures {
			rootSlots[cell] = true
		}
		for _, child := range children[summaries[i].RunID] {
			pending = append(pending, pendingRerun{id: child, parent: summaries[i].RunID, slots: rootSlots})
		}
		visitedEdges := map[rerunEdge]bool{}
		relevant := []rerunResultScope{}
		for len(pending) != 0 {
			item := pending[0]
			pending = pending[1:]
			edge := rerunEdge{parent: item.parent, child: item.id}
			if visitedEdges[edge] {
				continue
			}
			visitedEdges[edge] = true
			child, ok := record(item.id)
			if !ok || child.record.RerunOf != item.parent {
				continue
			}
			childSlots := rerunScopeSlots(item.slots, child.record.Plan)
			if len(childSlots) == 0 {
				continue
			}
			for _, grandchild := range children[item.id] {
				pending = append(pending, pendingRerun{id: grandchild, parent: item.id, slots: childSlots})
			}
			finished, ok := archive(item.id)
			if !ok {
				continue
			}
			relevant = append(relevant, rerunResultScope{archive: finished, slots: childSlots})
		}
		if len(relevant) == 0 {
			continue
		}

		if resolution := resolveOriginalFailures(root, originalFailures, relevant); resolution != nil {
			summaries[i].RerunResolution = resolution
		}
	}
}

func readRerunRecord(runsRoot, runID string) rerunArchive {
	archive := rerunArchive{}
	if validRunID(runID) != nil {
		return archive
	}
	dir := filepath.Join(runsRoot, runID)
	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		return archive
	}
	if err = json.Unmarshal(raw, &archive.record); err != nil {
		return archive
	}
	if archive.record.RunID != runID {
		return archive
	}
	archive.runOK = true
	return archive
}

func readRerunResult(runsRoot string, archive rerunArchive) rerunArchive {
	archive.resultRead = true
	dir := filepath.Join(runsRoot, archive.record.RunID)
	raw, err := os.ReadFile(filepath.Join(dir, "result.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return archive
	}
	if err != nil {
		return archive
	}
	var result Result
	if err = json.Unmarshal(raw, &result); err != nil {
		return archive
	}
	if result.RunID != "" && result.RunID != archive.record.RunID {
		return archive
	}
	archive.cells = result.Cells
	archive.resultValid = true
	return archive
}

func failedOriginalSlots(root rerunArchive) map[CellRef]CellResult {
	latest := map[CellRef]CellResult{}
	for _, result := range root.cells {
		if !verdictStatus(result.Status) || !slotSelected(root.record.Plan, result.CaseID, result.DeviceID) {
			continue
		}
		cell := CellRef{CaseID: result.CaseID, DeviceID: result.DeviceID}
		current, exists := latest[cell]
		if !exists || rerunCellNewer(root, result, current) {
			latest[cell] = result
		}
	}
	failed := map[CellRef]CellResult{}
	for cell, result := range latest {
		if result.Status == StatusFailed {
			failed[cell] = result
		}
	}
	return failed
}

func resolveOriginalFailures(root rerunArchive, failed map[CellRef]CellResult, reruns []rerunResultScope) *RerunResolution {
	merged := map[CellRef]rerunSlotState{}
	qualified := false
	for cell, result := range failed {
		merged[cell] = rerunSlotState{
			status:      StatusFailed,
			attempt:     result.Attempt,
			finishedAt:  cellFinishedAt(root, result),
			finishedRun: root.record.RunID,
		}
	}
	for _, scope := range reruns {
		for _, result := range scope.archive.cells {
			cell := CellRef{CaseID: result.CaseID, DeviceID: result.DeviceID}
			state, originalFailure := merged[cell]
			if !originalFailure || !verdictStatus(result.Status) || !scope.slots[cell] {
				continue
			}
			qualified = true
			if rerunCellStateNewer(scope.archive, result, state) {
				merged[cell] = rerunSlotState{
					status:      result.Status,
					attempt:     result.Attempt,
					finishedAt:  cellFinishedAt(scope.archive, result),
					finishedRun: scope.archive.record.RunID,
				}
			}
		}
	}

	if !qualified {
		return nil
	}
	recovered := 0
	for cell := range failed {
		state := merged[cell]
		if state.status == StatusPassed {
			recovered++
		}
	}
	status := RerunResolutionFailed
	if recovered == len(failed) {
		status = RerunResolutionPassed
	}
	return &RerunResolution{
		OriginalFailures:  len(failed),
		RecoveredFailures: recovered,
		Status:            status,
	}
}

func verdictStatus(status string) bool {
	return status == StatusPassed || status == StatusFailed
}

func rerunScopeSlots(slots map[CellRef]bool, plan Plan) map[CellRef]bool {
	selected := map[CellRef]bool{}
	for cell := range slots {
		if slotSelected(plan, cell.CaseID, cell.DeviceID) {
			selected[cell] = true
		}
	}
	return selected
}

func slotSelected(plan Plan, caseID, deviceID string) bool {
	if len(plan.Cells) == 0 {
		caseFound, deviceFound := false, false
		for _, item := range plan.Cases {
			if item.CaseID == caseID {
				caseFound = true
				break
			}
		}
		for _, item := range plan.Devices {
			if item == deviceID {
				deviceFound = true
				break
			}
		}
		return caseFound && deviceFound
	}
	for _, item := range plan.Cells {
		if item.CaseID == caseID && item.DeviceID == deviceID {
			return true
		}
	}
	return false
}

func rerunCellNewer(archive rerunArchive, candidate, current CellResult) bool {
	candidateFinished, currentFinished := cellFinishedAt(archive, candidate), cellFinishedAt(archive, current)
	if !candidateFinished.Equal(currentFinished) {
		return candidateFinished.After(currentFinished)
	}
	if candidate.Attempt != current.Attempt {
		return candidate.Attempt > current.Attempt
	}
	return candidate.StartedAt > current.StartedAt
}

func rerunCellStateNewer(archive rerunArchive, candidate CellResult, current rerunSlotState) bool {
	candidateFinished := cellFinishedAt(archive, candidate)
	if !candidateFinished.Equal(current.finishedAt) {
		return candidateFinished.After(current.finishedAt)
	}
	if archive.record.RunID == current.finishedRun && candidate.Attempt != current.attempt {
		return candidate.Attempt > current.attempt
	}
	return archive.record.RunID > current.finishedRun
}

func cellFinishedAt(archive rerunArchive, result CellResult) time.Time {
	if finished := parseRerunTime(result.FinishedAt); !finished.IsZero() {
		return finished
	}
	return parseRerunTime(archive.record.FinishedAt)
}

func parseRerunTime(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return parsed
}
