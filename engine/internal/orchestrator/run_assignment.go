package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

func (o *Orchestrator) assignmentSignal(runID string) chan struct{} {
	signal, _ := o.assignmentWake.LoadOrStore(runID, make(chan struct{}, 1))
	return signal.(chan struct{})
}
func (o *Orchestrator) notifyAssignments(runID string) {
	select {
	case o.assignmentSignal(runID) <- struct{}{}:
	default:
	}
}
func assignmentFor(run contracts.Run, cellID string) (contracts.RunCellAssignment, bool) {
	for _, assignment := range run.Assignments {
		if assignment.CellID == cellID {
			return assignment, true
		}
	}
	return contracts.RunCellAssignment{}, false
}

// The store's device revision guards the read-only Authority admission until the
// assignment commits; acquiring the actual device remains the lane's operation.
func (o *Orchestrator) assignmentDevice(ctx context.Context, run contracts.Run, id string) (contracts.Device, store.Doc, error) {
	device, err := o.Authority.ValidateRunDevice(ctx, run.WorkspaceID, id, run.RunID)
	if err != nil {
		return device, store.Doc{}, err
	}
	var current contracts.Device
	revision, err := o.Store.Get(ctx, "device", id, &current)
	if err != nil {
		return device, store.Doc{}, err
	}
	if !reflect.DeepEqual(device, current) {
		return device, store.Doc{}, errors.New("RUN_ASSIGNMENT_DEVICE_CHANGED")
	}
	return device, store.Doc{Kind: "device", ID: id, Expected: &revision, ReadOnly: true}, nil
}

// Assign changes the ownership of never-started cells as one CAS transaction.
// An attempt is irreversible provenance, irrespective of its eventual verdict.
func (o *Orchestrator) Assign(ctx context.Context, workspace, runID string, expected int64, changes []contracts.RunAssignmentChange, sessions map[string]string) (contracts.Run, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	run, revision, err := o.storedRun(ctx, workspace, runID)
	if err != nil {
		return run, err
	}
	if run.SealedAt != "" || run.CancelRequested || run.Kind == "exploration" {
		return run, errors.New("RUN_NOT_ASSIGNABLE")
	}
	if run.AssignmentRevision != expected {
		return run, errors.New("RUN_ASSIGNMENT_CONFLICT")
	}
	if len(changes) == 0 {
		return run, errors.New("RUN_ASSIGNMENT_BATCH_REQUIRED")
	}
	plan, err := o.runPlan(ctx, run)
	if err != nil {
		return run, err
	}
	var definition workersup.Definition
	if _, err = o.Store.GetInWorkspace(ctx, "definition", run.DefinitionHash, workspace, &definition); err != nil {
		return run, err
	}
	_, workspaceGuard, err := o.workspaceBoundary(ctx, workspace)
	if err != nil {
		return run, err
	}
	docs := []store.Doc{workspaceGuard}
	planned := map[string]PlannedCase{}
	for _, cell := range plan.Cells {
		planned[cell.CellID] = cell
	}
	seen := map[string]bool{}
	admitted := map[string]contracts.Device{}
	added := []string{}
	attempted := map[string]bool{}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err = o.Store.Get(ctx, "attempt", id, &attempt); err != nil {
			return run, err
		}
		attempted[attempt.CellID] = true
	}
	for _, change := range changes {
		if change.CellID == "" || seen[change.CellID] {
			return run, errors.New("RUN_ASSIGNMENT_CELL_INVALID")
		}
		seen[change.CellID] = true
		cell, exists := planned[change.CellID]
		if !exists || !cell.Applicable {
			return run, errors.New("RUN_ASSIGNMENT_CELL_INVALID")
		}
		assignment, exists := assignmentFor(run, change.CellID)
		if !exists {
			return run, errors.New("RUN_ASSIGNMENT_CELL_INVALID")
		}
		if len(assignment.AttemptIDs) != 0 || assignment.State != "pending" {
			return run, errors.New("RUN_CELL_ALREADY_STARTED")
		}
		// The immutable original attempts are checked independently of the summary.
		if attempted[change.CellID] {
			return run, errors.New("RUN_CELL_ALREADY_STARTED")
		}

		if change.DeviceID == "" {
			continue
		}
		if contains(run.CancelledDeviceIDs, change.DeviceID) {
			if _, active := o.assignmentLanes.Load(run.RunID + "/" + change.DeviceID); active {
				return run, errors.New("RUN_ASSIGNMENT_DEVICE_CLOSING")
			}
		}
		device, exists := admitted[change.DeviceID]
		if !exists {
			var guard store.Doc
			device, guard, err = o.assignmentDevice(ctx, run, change.DeviceID)
			if err != nil {
				return run, err
			}
			admitted[change.DeviceID] = device
			docs = append(docs, guard)
			added = append(added, change.DeviceID)
		}
		if device.Platform != cell.Platform || device.Kind != cell.RuntimeKind || (cell.RequiredDeviceID != "" && cell.RequiredDeviceID != change.DeviceID) {
			return run, errors.New("RUN_ASSIGNMENT_TARGET_MISMATCH")
		}
	}
	network := maps.Clone(run.NetworkSessions)
	if network == nil && len(sessions) > 0 {
		network = map[string]string{}
	}
	for device, session := range sessions {
		if _, exists := admitted[device]; !exists {
			return run, errors.New("NETWORK_SESSION_SELECTION_INVALID")
		}
		if network[device] == session {
			continue
		}
		if _, active := o.assignmentLanes.Load(run.RunID + "/" + device); active {
			return run, errors.New("RUN_ASSIGNMENT_NETWORK_IN_USE")
		}
		if admitted[device].HoldID != "" {
			return run, errors.New("RUN_ASSIGNMENT_NETWORK_IN_USE")
		}
		if previous := network[device]; previous != "" {
			// This map selects the next lane's session. Preserve the old selection
			// until the old lane has released its hold and returned its session.
			// Historical attempts keep their original binding and evidence.
			var original contracts.NetworkSession
			revision, readErr := o.Store.GetInWorkspace(ctx, "network_session", previous, workspace, &original)
			if readErr != nil {
				return run, readErr
			}
			if original.DeviceID != device || original.Owner.RunID == runID || (original.State != "active" && original.State != "ended") {
				return run, errors.New("RUN_ASSIGNMENT_NETWORK_IN_USE")
			}
			docs = append(docs, store.Doc{Kind: "network_session", ID: previous, Workspace: workspace, Expected: &revision, ReadOnly: true})
		}
		network[device] = session
	}
	selected := map[string]string{}
	for _, device := range added {
		if session := network[device]; session != "" {
			selected[device] = session
		}
	}
	if err = o.validateDeviceAdmission(ctx, definition, added, selected); err != nil {
		return run, err
	}
	// Keep a case in the queue if its replacement cannot run the frozen
	// network plan. Registering a failed preparation attempt locks the cell.
	needs := map[string]bool{}
	for _, change := range changes {
		if change.DeviceID != "" && planned[change.CellID].NetworkRequired {
			needs[change.DeviceID] = true
		}
	}
	resolved, err := o.resolveNetworkSessions(ctx, workspace, run.DefinitionHash, func(platform string) string { return frozenApp(definition, platform) }, added, selected, needs)
	if err != nil {
		return run, err
	}
	for device, session := range resolved {
		if selected[device] == "" {
			// A lane that already passed Borrow cannot gain a Session afterwards.
			if _, active := o.assignmentLanes.Load(run.RunID + "/" + device); active || admitted[device].HoldID != "" {
				return run, errors.New("RUN_ASSIGNMENT_NETWORK_IN_USE")
			}
			if network == nil {
				network = map[string]string{}
			}
			network[device] = session
		}
	}
	run.NetworkSessions = network
	run.AssignmentRevision++
	for i := range run.Assignments {
		for _, change := range changes {
			if run.Assignments[i].CellID == change.CellID {
				run.Assignments[i].DeviceID = change.DeviceID
				run.Assignments[i].AssignmentRevision = run.AssignmentRevision
				run.Assignments[i].Reason = ""
				if change.DeviceID == "" {
					run.Assignments[i].Reason = "explicitly_unassigned"
				}
			}
		}
	}
	for _, id := range added {
		if !contains(run.DeviceIDs, id) {
			run.DeviceIDs = append(append([]string{}, run.DeviceIDs...), id)
			docs = append(docs, selectionDeviceSnapshotDocument(run, admitted[id]))
		}
		// An explicitly re-admitted, fully closed lane may be used again. Its old
		// attempts and cancellation history remain in the events and assignments.
		cancelled := []string{}
		for _, previous := range run.CancelledDeviceIDs {
			if previous != id {
				cancelled = append(cancelled, previous)
			}
		}
		run.CancelledDeviceIDs = cancelled
	}
	docs = append(docs, store.Doc{Kind: "run", ID: runID, Workspace: workspace, Value: run, Expected: &revision})
	raw, _ := json.Marshal(changes)
	if err = o.Store.Batch(ctx, docs, "run.assigned", runID, map[string]any{"assignmentRevision": run.AssignmentRevision, "assignments": json.RawMessage(raw)}); err != nil {
		return run, err
	}
	o.notifyAssignments(runID)
	return run, nil
}
