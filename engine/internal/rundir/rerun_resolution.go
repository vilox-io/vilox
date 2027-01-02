package rundir

import (
	"encoding/json"
	"errors"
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
	record              Record
	cells               []CellResult
	passes              map[CellRef]map[int]bool
	runOK               bool
	resultValid         bool
	stoppedBetweenCells bool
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

// A rerun is part of the same history only across matching case, application
// and device slots. A continuation may itself be cancelled, so looking only at
// the selected run's direct children would miss a later sibling continuation.
type rerunHistory struct {
	runsRoot string
	links    map[string][]string
}

func newRerunHistory(workspaceRoot string, summaries []Summary) rerunHistory {
	h := rerunHistory{runsRoot: filepath.Join(workspaceRoot, "runs"), links: make(map[string][]string)}
	for _, run := range summaries {
		if run.RerunOf == "" || validRunID(run.RerunOf) != nil || validRunID(run.RunID) != nil {
			continue
		}
		h.links[run.RerunOf] = append(h.links[run.RerunOf], run.RunID)
		h.links[run.RunID] = append(h.links[run.RunID], run.RerunOf)
	}
	return h
}

// families returns whole archive lineages, parents first. Resolution filters
// the slots within a lineage, but deleting even a single bridge archive can
// disconnect later continuations. An older orphan starts its own family.
func (h rerunHistory) families(summaries []Summary) ([][]Summary, error) {
	byID := make(map[string]Summary, len(summaries))
	for _, row := range summaries {
		byID[row.RunID] = row
	}
	var families [][]Summary
	total := 0
	for _, row := range summaries {
		if _, exists := byID[row.RerunOf]; exists {
			continue
		}
		family := []Summary{row}
		for i := 0; i < len(family); i++ {
			parent := family[i]
			for _, id := range h.links[parent.RunID] {
				if child, ok := byID[id]; ok && child.RerunOf == parent.RunID {
					family = append(family, child)
				}
			}
		}
		total += len(family)
		families = append(families, family)
	}
	if total != len(summaries) {
		return nil, errors.New("RUN_RERUN_LINEAGE_INVALID")
	}
	return families, nil
}

func (h rerunHistory) related(root rerunArchive) []rerunResultScope {
	if len(h.links[root.record.RunID]) == 0 {
		return nil
	}
	created := parseRerunTime(root.record.CreatedAt)
	seen := map[string]bool{root.record.RunID: true}
	pending := []rerunResultScope{{archive: root, slots: rerunCellSet(root)}}
	var related []rerunResultScope
	for len(pending) > 0 {
		current := pending[0]
		pending = pending[1:]
		for _, id := range h.links[current.archive.record.RunID] {
			if seen[id] {
				continue
			}
			seen[id] = true
			item := readRerunRecord(h.runsRoot, id)
			if !item.runOK {
				// The selected file still describes this edge, but its child cannot
				// prove which slots it started. Do not suggest these slots for dispatch.
				related = append(related, rerunResultScope{slots: current.slots})
				continue
			}
			slots := rerunScopeSlots(current.slots, item.record.Plan)
			if len(slots) == 0 {
				continue
			}
			pending = append(pending, rerunResultScope{archive: item, slots: slots})
			finished := parseRerunTime(item.record.FinishedAt)
			if root.record.RerunOf != "" && !finished.IsZero() && finished.Before(created) {
				// Earlier attempts cannot consume a new, explicitly requested rerun.
				continue
			}
			related = append(related, rerunResultScope{archive: item, slots: slots})
		}
	}
	// Visit likely winners first to avoid reading superseded traces. Actual
	// precedence still uses cell timestamps, including for out-of-order runs.
	sort.SliceStable(related, func(i, j int) bool {
		return related[i].archive.record.FinishedAt > related[j].archive.record.FinishedAt
	})
	latest := make(map[CellRef]rerunSlotState)
	for i := range related {
		scope := &related[i]
		if Terminal(scope.archive.record.Status) {
			scope.archive = readRerunCells(h.runsRoot, *scope, latest)
		}
	}
	return related
}

func rerunnableRoot(record Record) bool {
	return record.RerunOf == "" && (NeedsRerun(record.Status) || record.Status == StatusCancelled)
}

// ApplyRerunResolutions reads only histories with reruns. Original rows and
// their archived evidence are never changed.
func ApplyRerunResolutions(workspaceRoot string, summaries []Summary) {
	history := newRerunHistory(workspaceRoot, summaries)
	for i := range summaries {
		row := &summaries[i]
		if row.RerunOf != "" || len(history.links[row.RunID]) == 0 {
			continue
		}
		root := readRerunRecord(history.runsRoot, row.RunID)
		if !root.runOK || !rerunnableRoot(root.record) {
			continue
		}
		root = readRerunResult(history.runsRoot, root)
		if root.resultValid {
			row.RerunResolution = resolveRerunOutcome(root, history.related(root))
		}
	}
}

func neverDispatched(cell CellResult) bool {
	return (cell.Status == StatusCancelled || cell.Status == StatusInterrupted) &&
		cell.Reason == ReasonNotDispatched && cell.Attempt == 1 && cell.Attempts == 1
}

// BeginExecution creates the attempt directory before the first operation.
// A queue placeholder cannot overrule a conflicting trace or a live result.
func (archive rerunArchive) undispatched(workspace string) map[CellRef]bool {
	if !archive.resultValid || archive.record.ArchiveError != "" {
		return nil
	}
	slots := make(map[CellRef]bool)
	for _, cell := range archive.cells {
		if !neverDispatched(cell) || cell.EvidenceIncomplete || cell.App != nil || cell.FailedStep != 0 {
			continue
		}
		if noAttemptStarted(workspace, archive.record.RunID, cell) {
			slots[CellRef{CaseID: cell.CaseID, DeviceID: cell.DeviceID}] = true
		}
	}
	return slots
}

// RerunStatus derives display state and the safe continuation selection from
// the same archives. Live children reserve their whole plan. Missing evidence
// cannot establish that a device action never ran.
func RerunStatus(workspaceRoot string, record Record, matrix []CellResult) (*RerunResolution, []CellRef, error) {
	if !Terminal(record.Status) {
		return nil, nil, nil
	}
	pending := slices.ContainsFunc(matrix, neverDispatched)
	if !pending && !rerunnableRoot(record) {
		return nil, nil, nil
	}
	summaries, err := List(workspaceRoot)
	if err != nil {
		return nil, nil, err
	}
	history := newRerunHistory(workspaceRoot, summaries)
	if !pending && len(history.links[record.RunID]) == 0 {
		return nil, nil, nil
	}
	// Use the same result identity and terminal checks as the history list.
	// A displayed matrix alone cannot expose a conflicting running row.
	root := readRerunResult(history.runsRoot, rerunArchive{record: record})
	if !root.resultValid {
		return nil, nil, nil
	}
	remaining := make([]CellRef, 0)
	if pending {
		available := root.undispatched(workspaceRoot)
		for _, cell := range matrix {
			ref := CellRef{CaseID: cell.CaseID, DeviceID: cell.DeviceID}
			if neverDispatched(cell) && available[ref] {
				remaining = append(remaining, ref)
			}
		}
	}
	if len(remaining) == 0 && !rerunnableRoot(record) {
		return nil, nil, nil
	}
	related := history.related(root)
	var resolution *RerunResolution
	if rerunnableRoot(record) {
		resolution = resolveRerunOutcome(root, related)
	}
	if len(remaining) == 0 || len(related) == 0 {
		return resolution, remaining, nil
	}
	consumed := make(map[CellRef]bool)
	for _, scope := range related {
		untouched := scope.archive.undispatched(workspaceRoot)
		for cell := range scope.slots {
			if !untouched[cell] {
				consumed[cell] = true
			}
		}
	}
	return resolution, slices.DeleteFunc(remaining, func(cell CellRef) bool { return consumed[cell] }), nil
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
	return readRerunCells(runsRoot, rerunResultScope{archive: archive}, nil)
}

func readRerunCells(runsRoot string, scope rerunResultScope, latest map[CellRef]rerunSlotState) rerunArchive {
	archive := scope.archive
	dir := filepath.Join(runsRoot, archive.record.RunID)
	raw, err := os.ReadFile(filepath.Join(dir, "result.json"))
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
	// A terminal header can outlive a partial result write. Keep the rows
	// for dispatch history, but never certify an unfinished result.
	archive.resultValid = len(result.Running) == 0 && (result.Status == "" || result.Status == archive.record.Status)
	if !slices.Equal(archive.record.CleanupErrors, result.CleanupErrors) {
		archive.record.CleanupErrors = slices.Concat(archive.record.CleanupErrors, result.CleanupErrors)
	}
	plan := archive.record.Plan
	apps := plan.CaseAppIDs()
	archive.passes = make(map[CellRef]map[int]bool)
	hasCell := plan.CellMatcher()
	planned := result.Cells[:0]
	for _, row := range result.Cells {
		if !hasCell(row.CaseID, row.DeviceID) {
			continue
		}
		planned = append(planned, row)
		// Check every attempt before Matrix selects a representative for each cell.
		archive.resultValid = archive.resultValid && Terminal(row.Status)
		if plan.RerunOf == "" || row.Status != StatusPassed || row.Attempt < 1 || row.Attempt > max(1, plan.Repeat) ||
			row.App == nil || row.App.AppID != apps[row.CaseID] || row.EvidenceIncomplete {
			continue
		}
		cell := CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}
		if archive.passes[cell] == nil {
			archive.passes[cell] = map[int]bool{}
		}
		archive.passes[cell][row.Attempt] = true
	}
	archive.cells = Matrix(archive.record, planned)
	if !archive.resultValid {
		archive.passes = nil
		return archive
	}
	if archive.record.Status == StatusCancelled && result.Status == StatusCancelled {
		// A continuation can complete several slots and then be cancelled
		// before dispatching the rest. Only that clean boundary is reusable.
		archive.stoppedBetweenCells = slices.ContainsFunc(archive.cells, neverDispatched) &&
			!slices.ContainsFunc(archive.cells, func(cell CellResult) bool {
				return cell.Status != StatusPassed && cell.Status != StatusSkipped && !neverDispatched(cell)
			})
	}
	for _, row := range archive.cells {
		cell := CellRef{CaseID: row.CaseID, DeviceID: row.DeviceID}
		if row.Status != StatusPassed || len(archive.passes[cell]) == 0 || scope.slots != nil && scope.slots[cell] == "" {
			continue
		}
		candidate := rerunArchiveState(archive, row)
		newer, known := latest[cell]
		if (known && rerunStateNewer(newer, candidate)) || !rerunRecoveryTrusted(archive, cell, row, true) {
			delete(archive.passes, cell)
			continue
		}
		// Use the report's trace, step identity and attachment checks. A
		// partial continuation may only supersede another continuation.
		for attempt := 1; attempt <= row.Attempts; attempt++ {
			row.Attempt = attempt
			if reportAttempt(filepath.Dir(runsRoot), archive.record.RunID, row).EvidenceIncomplete {
				delete(archive.passes, cell)
				break
			}
		}
		if latest != nil && archive.passes[cell] != nil && archive.record.Status != StatusCancelled {
			latest[cell] = candidate
		}
	}
	return archive
}

func resolveRerunOutcome(root rerunArchive, reruns []rerunResultScope) *RerunResolution {
	if len(reruns) == 0 {
		return nil
	}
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
			original, exists := states[cell]
			if !exists || scope.slots[cell] == "" || result.Attempts == 0 || neverDispatched(result) ||
				(!NeedsRerun(result.Status) && result.Status != StatusPassed) {
				continue
			}
			attempted = true
			if result.Status == StatusPassed &&
				!rerunRecoveryTrusted(scope.archive, cell, result, neverDispatched(original.result)) {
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
		if state.result.Status == StatusUnverified || state.result.Status == StatusCancelled || neverDispatched(state.result) {
			resolution.RemainingUnverified++
		} else if rerunRealFailure(state.result.Status) {
			resolution.Status = RerunResolutionFailed
		}
		if !NeedsRerun(original.Status) && !neverDispatched(original) {
			continue
		}
		if neverDispatched(original) {
			resolution.OriginalUndispatched++
		} else if original.Status == StatusUnverified {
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
		if neverDispatched(original) {
			resolution.RecoveredUndispatched++
		} else if original.Status == StatusUnverified {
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

func rerunRecoveryTrusted(archive rerunArchive, cell CellRef, result CellResult, continuation bool) bool {
	if result.EvidenceIncomplete || archive.record.ArchiveError != "" {
		return false
	}
	if archive.record.Status == StatusInterrupted ||
		archive.record.Status == StatusCancelled && !(continuation && archive.stoppedBetweenCells) {
		return false
	}
	repeat := max(1, archive.record.Repeat)
	if result.Attempts != repeat || len(archive.passes[cell]) != repeat {
		return false
	}
	for _, cleanup := range archive.record.CleanupErrors {
		if cleanup.DeviceID == "" || cleanup.DeviceID == result.DeviceID {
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
	// A different application breaks the lineage. Matching unnamed slots
	// still consume a continuation, but cannot prove recovery of an app.
	apps := plan.CaseAppIDs()
	selected := map[CellRef]string{}
	hasCell := plan.CellMatcher()
	for cell, appID := range slots {
		if childApp, found := apps[cell.CaseID]; found && childApp == appID && hasCell(cell.CaseID, cell.DeviceID) {
			selected[cell] = appID
		}
	}
	return selected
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
