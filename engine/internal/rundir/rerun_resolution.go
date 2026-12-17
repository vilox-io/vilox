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

// RerunResolution is the display-only outcome of one rerunnable original run
// after applying finished descendant reruns to the original case × device
// slots.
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
	result       CellResult
	finishedAt   time.Time
	runFinished  time.Time
	runCreatedAt time.Time
	finishedRun  string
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
func ApplyRerunResolutions(workspaceRoot string, summaries []Summary, onlyRunID string) {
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
		if onlyRunID != "" && summaries[i].RunID != onlyRunID {
			continue
		}
		if summaries[i].RerunOf != "" || !NeedsRerun(summaries[i].Status) {
			continue
		}
		if len(children[summaries[i].RunID]) == 0 {
			continue
		}
		root, ok := archive(summaries[i].RunID)
		if !ok {
			continue
		}
		originalFailures := rerunOriginalSlots(root)
		if len(originalFailures) == 0 {
			continue
		}

		type pendingRerun struct {
			id     string
			parent string
			slots  map[CellRef]bool
		}
		pending := []pendingRerun{}
		// Descendants inherit the full original matrix. Restricting the scope to
		// original failures would let a descendant regression on a cell that
		// passed initially disappear behind a successful recovery elsewhere.
		rootSlots := rerunCellSet(root.cells)
		for _, child := range children[summaries[i].RunID] {
			pending = append(pending, pendingRerun{
				id: child, parent: summaries[i].RunID, slots: rootSlots,
			})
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
				pending = append(pending, pendingRerun{
					id: grandchild, parent: item.id, slots: childSlots,
				})
			}
			finished, ok := archive(item.id)
			if !ok {
				continue
			}
			relevant = append(relevant, rerunResultScope{
				archive: finished,
				slots:   childSlots,
			})
		}
		if len(relevant) == 0 {
			continue
		}

		if resolution := resolveRerunOutcome(
			root, originalFailures, relevant,
		); resolution != nil {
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
	archive.cells = aggregatePlannedCells(archive.record.Plan, result.Cells)
	archive.resultValid = true
	return archive
}

func aggregatePlannedCells(plan Plan, rows []CellResult) []CellResult {
	planned := make([]CellResult, 0, len(rows))
	for _, result := range rows {
		if slotSelected(plan, result.CaseID, result.DeviceID) {
			planned = append(planned, result)
		}
	}
	return AggregateCells(planned)
}

func rerunOriginalSlots(root rerunArchive) map[CellRef]CellResult {
	failed := map[CellRef]CellResult{}
	for _, result := range root.cells {
		if result.Status == StatusUnverified || !NeedsRerun(result.Status) {
			continue
		}
		failed[CellRef{
			CaseID: result.CaseID, DeviceID: result.DeviceID,
		}] = result
	}
	return failed
}

func resolveRerunOutcome(
	root rerunArchive,
	originalFailures map[CellRef]CellResult,
	reruns []rerunResultScope,
) *RerunResolution {
	states := map[CellRef]rerunSlotState{}
	rootPassed := map[CellRef]bool{}
	originalUnverified := map[CellRef]bool{}
	for _, result := range root.cells {
		cell := CellRef{CaseID: result.CaseID, DeviceID: result.DeviceID}
		states[cell] = rerunArchiveState(root, result)
		rootPassed[cell] = result.Status == StatusPassed
		originalUnverified[cell] = result.Status == StatusUnverified
	}

	attempted := false
	for _, scope := range reruns {
		for _, result := range scope.archive.cells {
			cell := CellRef{CaseID: result.CaseID, DeviceID: result.DeviceID}
			current, exists := states[cell]
			if !exists || !scope.slots[cell] ||
				(!NeedsRerun(result.Status) && result.Status != StatusPassed) {
				continue
			}
			attempted = true
			if result.Status == StatusPassed &&
				!rerunRecoveryTrusted(scope.archive, result) {
				continue
			}
			candidate := rerunArchiveState(scope.archive, result)
			if rerunStatePreferred(candidate, current) {
				states[cell] = candidate
			}
		}
	}
	if !attempted {
		return nil
	}

	recovered := 0
	for cell := range originalFailures {
		if states[cell].result.Status == StatusPassed {
			recovered++
		}
	}
	regressed := false
	for cell, passed := range rootPassed {
		if passed && states[cell].result.Status != StatusPassed {
			regressed = true
			break
		}
	}
	unresolved := false
	for cell, unverified := range originalUnverified {
		if unverified && states[cell].result.Status != StatusPassed {
			unresolved = true
			break
		}
	}
	status := RerunResolutionFailed
	if recovered == len(originalFailures) && !regressed && !unresolved {
		status = RerunResolutionPassed
	}
	return &RerunResolution{
		OriginalFailures:  len(originalFailures),
		RecoveredFailures: recovered,
		Status:            status,
	}
}

func rerunStatePreferred(candidate, current rerunSlotState) bool {
	if current.result.Status == StatusFailed && candidate.result.Status == StatusUnverified {
		return false
	}
	if current.result.Status == StatusUnverified && candidate.result.Status == StatusFailed {
		return true
	}
	return rerunStateNewer(candidate, current)
}

func rerunRecoveryTrusted(archive rerunArchive, result CellResult) bool {
	if result.EvidenceIncomplete {
		return false
	}
	if archive.record.Status == StatusInterrupted ||
		archive.record.Status == StatusCancelled {
		return false
	}
	repeat := archive.record.Repeat
	if repeat < 1 {
		repeat = 1
	}
	if result.PassedAttempts < repeat {
		return false
	}
	for _, cleanup := range archive.record.CleanupErrors {
		if cleanup.DeviceID == result.DeviceID {
			return false
		}
	}
	return true
}

func rerunArchiveState(archive rerunArchive, result CellResult) rerunSlotState {
	return rerunSlotState{
		result:       result,
		finishedAt:   cellFinishedAt(archive, result),
		runFinished:  parseRerunTime(archive.record.FinishedAt),
		runCreatedAt: parseRerunTime(archive.record.CreatedAt),
		finishedRun:  archive.record.RunID,
	}
}

func rerunStateNewer(candidate, current rerunSlotState) bool {
	if !candidate.finishedAt.Equal(current.finishedAt) {
		return candidate.finishedAt.After(current.finishedAt)
	}
	if !candidate.runFinished.Equal(current.runFinished) {
		return candidate.runFinished.After(current.runFinished)
	}
	if !candidate.runCreatedAt.Equal(current.runCreatedAt) {
		return candidate.runCreatedAt.After(current.runCreatedAt)
	}
	return candidate.finishedRun > current.finishedRun
}

func rerunCellSet(cells []CellResult) map[CellRef]bool {
	selected := map[CellRef]bool{}
	for _, result := range cells {
		selected[CellRef{
			CaseID: result.CaseID, DeviceID: result.DeviceID,
		}] = true
	}
	return selected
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
