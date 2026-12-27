package rundir

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
)

const (
	RerunResolutionPassed     = StatusPassed
	RerunResolutionFailed     = StatusFailed
	RerunResolutionUnverified = StatusUnverified
)

// RerunResolution is the display-only outcome of one rerunnable original run
// after applying finished descendant reruns to the original case × device
// slots.
type RerunResolution = contracts.RunRerunResolution

type rerunArchive struct {
	record      Record
	cells       []CellResult
	passes      map[CellRef]map[int]bool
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
	slots   map[CellRef]string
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
		if !slices.ContainsFunc(root.cells, func(cell CellResult) bool { return NeedsRerun(cell.Status) }) {
			continue
		}

		type pendingRerun struct {
			id     string
			parent string
			slots  map[CellRef]string
		}
		pending := []pendingRerun{}
		// Descendants inherit the full original matrix. Restricting the scope to
		// original failures would let a descendant regression on a cell that
		// passed initially disappear behind a successful recovery elsewhere.
		rootSlots := rerunCellSet(root)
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

		summaries[i].RerunResolution = resolveRerunOutcome(root, relevant)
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
	plan := archive.record.Plan
	apps := plan.CaseAppIDs()
	archive.passes = make(map[CellRef]map[int]bool)
	planned := make([]CellResult, 0, len(result.Cells))
	for _, row := range result.Cells {
		if !plan.HasCell(row.CaseID, row.DeviceID) {
			continue
		}
		planned = append(planned, row)
		if plan.RerunOf == "" || row.Status != StatusPassed || row.Attempt < 1 || row.Attempt > max(1, plan.Repeat) ||
			(row.App != nil && row.App.AppID != apps[row.CaseID]) {
			continue
		}
		cell := CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}
		if archive.passes[cell] == nil {
			archive.passes[cell] = map[int]bool{}
		}
		archive.passes[cell][row.Attempt] = true
	}
	archive.cells = AggregateCells(planned)
	archive.resultValid = true
	return archive
}

func resolveRerunOutcome(root rerunArchive, reruns []rerunResultScope) *RerunResolution {
	states := map[CellRef]rerunSlotState{}
	for _, result := range root.cells {
		cell := CellRef{CaseID: result.CaseID, DeviceID: result.DeviceID}
		states[cell] = rerunArchiveState(root, result)
	}

	attempted := false
	candidates := map[CellRef][]rerunSlotState{}
	for _, scope := range reruns {
		for _, result := range scope.archive.cells {
			cell := CellRef{CaseID: result.CaseID, DeviceID: result.DeviceID}
			if _, exists := states[cell]; !exists || scope.slots[cell] == "" ||
				(!NeedsRerun(result.Status) && result.Status != StatusPassed) {
				continue
			}
			attempted = true
			if result.Status == StatusPassed &&
				!rerunRecoveryTrusted(scope.archive, cell, result) {
				continue
			}
			candidates[cell] = append(candidates[cell], rerunArchiveState(scope.archive, result))
		}
	}
	if !attempted {
		return nil
	}

	// Rerun archives arrive newest first. Comparing each candidate only with
	// the current state makes the result depend on that order: an older pass
	// could jump over a newer unverified rerun that was not allowed to mask a
	// failure. Apply every cell's candidates oldest first instead.
	for cell, items := range candidates {
		sort.SliceStable(items, func(i, j int) bool {
			return rerunStateNewer(items[j], items[i])
		})
		current := states[cell]
		for _, candidate := range items {
			if rerunStatePreferred(candidate, current) {
				current = candidate
			}
		}
		states[cell] = current
	}

	resolution := &RerunResolution{Status: RerunResolutionPassed}
	for _, original := range root.cells {
		cell := CellRef{CaseID: original.CaseID, DeviceID: original.DeviceID}
		state := states[cell]
		if state.result.Status == StatusUnverified {
			resolution.RemainingUnverified++
		} else if rerunRealFailure(state.result.Status) {
			resolution.Status = RerunResolutionFailed
		}
		if !NeedsRerun(original.Status) {
			continue
		}
		if original.Status == StatusUnverified {
			resolution.OriginalUnverified++
			if state.result.Status == StatusUnverified {
				resolution.UnresolvedUnverified++
			}
		} else {
			resolution.OriginalFailures++
		}
		if state.result.Status != StatusPassed {
			continue
		}
		if original.Status == StatusUnverified {
			resolution.RecoveredUnverified++
		} else {
			resolution.RecoveredFailures++
		}
		resolution.RecoveredCells = append(resolution.RecoveredCells, contracts.RunRecoveredCell{
			CaseID: cell.CaseID, DeviceID: cell.DeviceID,
			RunID: state.finishedRun, Attempt: int64(state.result.Attempt),
		})
	}
	if resolution.Status == RerunResolutionPassed && resolution.RemainingUnverified > 0 {
		resolution.Status = RerunResolutionUnverified
	}
	return resolution
}

func rerunRealFailure(status string) bool {
	return status != StatusUnverified && NeedsRerun(status)
}

func rerunStatePreferred(candidate, current rerunSlotState) bool {
	if rerunRealFailure(current.result.Status) && candidate.result.Status == StatusUnverified {
		return false
	}
	if current.result.Status == StatusUnverified && rerunRealFailure(candidate.result.Status) {
		return true
	}
	return rerunStateNewer(candidate, current)
}

func rerunRecoveryTrusted(archive rerunArchive, cell CellRef, result CellResult) bool {
	if result.EvidenceIncomplete || archive.record.ArchiveError != "" {
		return false
	}
	if archive.record.Status == StatusInterrupted ||
		archive.record.Status == StatusCancelled {
		return false
	}
	repeat := max(1, archive.record.Repeat)
	if result.Attempts != repeat || len(archive.passes[cell]) != repeat {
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

func rerunCellSet(root rerunArchive) map[CellRef]string {
	apps := root.record.CaseAppIDs()
	selected := map[CellRef]string{}
	for _, result := range root.cells {
		if result.App != nil && result.App.AppID != apps[result.CaseID] {
			continue
		}
		selected[CellRef{
			CaseID: result.CaseID, DeviceID: result.DeviceID,
		}] = apps[result.CaseID]
	}
	return selected
}

func rerunScopeSlots(slots map[CellRef]string, plan Plan) map[CellRef]string {
	// A current rerun resolves its own app. A different or unknown application
	// breaks this cell's lineage, including for descendants of that rerun.
	apps := plan.CaseAppIDs()
	selected := map[CellRef]string{}
	for cell, appID := range slots {
		if appID != "" && apps[cell.CaseID] == appID && plan.HasCell(cell.CaseID, cell.DeviceID) {
			selected[cell] = appID
		}
	}
	return selected
}

// HasCell matches the original pair. Plans without explicit cells span both axes.
func (plan Plan) HasCell(caseID, deviceID string) bool {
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
