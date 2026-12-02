package orchestrator

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

var errDeviceDisconnected = errors.New("DEVICE_DISCONNECTED")

type runLaneResult struct {
	device   string
	revision int64
	verdicts []contracts.Verdict
	failure  error
}

// An unassigned cell keeps the run running while this loop waits for an
// explicit assignment.
func (o *Orchestrator) executeAssignments(ctx context.Context, run contracts.Run, definition workersup.Definition, plan RunPlan) ([]contracts.Verdict, error) {
	executionCtx, cancelExecution := context.WithCancel(ctx)
	defer cancelExecution()
	signal := o.assignmentSignal(run.RunID)
	defer o.assignmentWake.Delete(run.RunID)
	done := make(chan runLaneResult)
	active := map[string]bool{}
	blocked := map[string]int64{}
	verdicts := []contracts.Verdict{}
	var failures error
	cancelled := ctx.Done()
	fatal := false
	for {
		if fatal || errors.Is(context.Cause(ctx), ErrStopping) {
			if len(active) == 0 {
				return verdicts, failures
			}
			result := <-done
			delete(active, result.device)
			verdicts = append(verdicts, result.verdicts...)
			failures = errors.Join(failures, result.failure)
			continue
		}
		current, err := o.Status(context.Background(), run.WorkspaceID, run.RunID)
		if err != nil {
			fatal = true
			cancelExecution()
			verdicts = append(verdicts, contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"run_assignment_state_unavailable"}, Flags: []string{}})
			if len(active) == 0 {
				return verdicts, failures
			}
		} else {
			pending := false
			devices := map[string]bool{}
			if !current.CancelRequested {
				for _, cell := range current.Assignments {
					// Stopping one device returns its untouched cells to the queue.
					// They keep the run open even when there is no other active lane.
					if cell.State != "pending" || len(cell.AttemptIDs) != 0 {
						continue
					}
					pending = true
					if cell.DeviceID == "" || active[cell.DeviceID] || contains(current.CancelledDeviceIDs, cell.DeviceID) {
						continue
					}
					if stopped, exists := blocked[cell.DeviceID]; exists && cell.AssignmentRevision <= stopped {
						continue
					}
					devices[cell.DeviceID] = true
				}
			}
			ids := []string{}
			for device := range devices {
				ids = append(ids, device)
			}
			sort.Strings(ids)
			for _, device := range ids {
				if errors.Is(context.Cause(ctx), ErrStopping) {
					break
				}
				minimum := int64(-1)
				if previous, exists := blocked[device]; exists {
					minimum = previous
				}
				snapshot, claimed, claimErr := o.claimRunLane(executionCtx, run, device, minimum)
				if claimErr != nil {
					if errors.Is(context.Cause(ctx), ErrStopping) && errors.Is(claimErr, context.Canceled) {
						break
					}
					fatal = true
					cancelExecution()
					verdicts = append(verdicts, contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"run_lane_claim_not_durable"}, Flags: []string{}})
					break
				}
				if !claimed {
					continue
				}
				active[device] = true
				go func(snapshot contracts.Run, device string, minimum int64) {
					values, failure := o.executeRunDevice(executionCtx, snapshot, definition, plan, device, minimum)
					o.assignmentLanes.Delete(run.RunID + "/" + device)
					done <- runLaneResult{device: device, revision: snapshot.AssignmentRevision, verdicts: values, failure: failure}
				}(snapshot, device, minimum)
			}
			if fatal || errors.Is(context.Cause(ctx), ErrStopping) {
				continue
			}

			if len(active) == 0 && (!pending || current.CancelRequested) {
				return verdicts, failures
			}
		}
		select {
		case result := <-done:
			delete(active, result.device)
			blocked[result.device] = result.revision
			verdicts = append(verdicts, result.verdicts...)
			failures = errors.Join(failures, result.failure)
			// A sealed case may finish while a resource close settles just after
			// the attempt snapshot. The lane finalizer has already released its
			// hold by the time this result arrives. Reassign only untouched cells
			// to the same device so the original queue can continue without an
			// operator click; the new revision is the durable wake-up.
			if o.disconnectedDevice(context.WithoutCancel(ctx), result.device) {
				if _, reassignErr := o.reassignDisconnectedCells(context.WithoutCancel(ctx), run, result.device); reassignErr != nil {
					slog.ErrorContext(ctx, "Disconnected run cells could not be reassigned", "runId", run.RunID,
						"deviceId", result.device, "error", reassignErr)
				}
			} else if _, continueErr := o.continuePendingDeviceCells(context.WithoutCancel(ctx), run, result.device); continueErr != nil {
				fatal = true
				cancelExecution()
				verdicts = append(verdicts, contracts.Verdict{
					Headline: "fail", ExitCode: 1,
					Reasons: []string{"run_continued_cells_not_assignable"}, Flags: []string{},
				})
			}
		case <-signal:
		case <-cancelled:
			cancelled = nil
			if errors.Is(context.Cause(ctx), ErrStopping) {
				continue
			}
			if _, err := o.transitionRun(context.Background(), run.WorkspaceID, run.RunID, runTransition{Kind: "cancel"}); err != nil && !errors.Is(err, context.Canceled) {
				verdicts = append(verdicts, contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"run_cancellation_not_durable"}, Flags: []string{}})
			}
		}
	}
}

// DeviceDisconnected cancels only the lanes currently running on this device.
// The cancellation cause lets the sealed attempt distinguish a device loss
// from an ordinary run or case cancellation.
func (o *Orchestrator) DeviceDisconnected(deviceID string) {
	if deviceID == "" {
		return
	}
	suffix := "/" + deviceID
	executions := []*deviceExecution{}
	o.mu.Lock()
	for key, execution := range o.deviceExecutions {
		if strings.HasSuffix(key, suffix) {
			executions = append(executions, execution)
		}
	}
	o.mu.Unlock()
	for _, execution := range executions {
		execution.cancel(errDeviceDisconnected)
	}
}

func (o *Orchestrator) disconnectedDevice(ctx context.Context, device string) bool {
	_, err := o.Authority.Device(ctx, device)
	return errors.Is(err, store.ErrNotFound)
}

// reassignDisconnectedCells moves only never-started cells to another device
// already selected for the same frozen target. Absence of a candidate leaves
// the cells pending; it is not a run-level assignment failure.
func (o *Orchestrator) reassignDisconnectedCells(ctx context.Context, run contracts.Run, device string) (bool, error) {
	current, err := o.Status(ctx, run.WorkspaceID, run.RunID)
	if err != nil || current.SealedAt != "" || current.CancelRequested {
		return false, err
	}
	plan, err := o.runPlan(ctx, current)
	if err != nil {
		return false, err
	}
	cells := map[string]PlannedCase{}
	for _, cell := range plan.Cells {
		cells[cell.CellID] = cell
	}
	counts := map[string]int{}
	for _, assignment := range current.Assignments {
		if assignment.State == "pending" && len(assignment.AttemptIDs) == 0 {
			counts[assignment.DeviceID]++
		}
	}
	selected := map[string]string{}
	changes := []contracts.RunAssignmentChange{}
	for _, assignment := range current.Assignments {
		if assignment.State != "pending" || assignment.DeviceID != device || len(assignment.AttemptIDs) != 0 {
			continue
		}
		cell, exists := cells[assignment.CellID]
		if !exists {
			return false, errors.New("RUN_ASSIGNMENT_CELL_INVALID")
		}
		key := cell.Platform + "/" + cell.RuntimeKind + "/" + cell.RequiredDeviceID
		candidate, chosen := selected[key]
		if !chosen {
			candidate = o.reassignmentCandidate(ctx, current, device, cell, counts)
			selected[key] = candidate
		}
		if candidate == "" {
			continue
		}
		changes = append(changes, contracts.RunAssignmentChange{CellID: assignment.CellID, DeviceID: candidate})
	}
	if len(changes) == 0 {
		return false, nil
	}
	_, err = o.Assign(ctx, current.WorkspaceID, current.RunID, current.AssignmentRevision, changes, nil)
	return err == nil, err
}

func (o *Orchestrator) reassignmentCandidate(ctx context.Context, run contracts.Run, exclude string, cell PlannedCase, counts map[string]int) string {
	candidate, fewest := "", 0
	for _, id := range run.DeviceIDs {
		if id == exclude || contains(run.CancelledDeviceIDs, id) {
			continue
		}
		if cell.RequiredDeviceID != "" && cell.RequiredDeviceID != id {
			continue
		}
		device, err := o.Authority.Device(ctx, id)
		if err != nil || device.Platform != cell.Platform || device.Kind != cell.RuntimeKind {
			continue
		}
		if candidate == "" || counts[id] < fewest || counts[id] == fewest && id < candidate {
			candidate, fewest = id, counts[id]
		}
	}
	return candidate
}

// continuePendingDeviceCells reopens only never-started cells already assigned
// to the same device after its completed lane has crossed the finalizer. It
// never reopens a cell with an attempt and never changes the network Session.
func (o *Orchestrator) continuePendingDeviceCells(ctx context.Context, run contracts.Run, device string) (bool, error) {
	current, err := o.Status(ctx, run.WorkspaceID, run.RunID)
	if err != nil || current.SealedAt != "" || current.CancelRequested ||
		contains(current.CancelledDeviceIDs, device) {
		return false, err
	}
	changes := []contracts.RunAssignmentChange{}
	for _, assignment := range current.Assignments {
		if assignment.State == "pending" && assignment.DeviceID == device &&
			len(assignment.AttemptIDs) == 0 {
			changes = append(changes, contracts.RunAssignmentChange{CellID: assignment.CellID, DeviceID: device})
		}
	}
	if len(changes) == 0 {
		return false, nil
	}
	_, err = o.Assign(ctx, run.WorkspaceID, run.RunID, current.AssignmentRevision, changes, nil)
	return err == nil, err
}

func (o *Orchestrator) nextRunCell(ctx context.Context, run contracts.Run, plan RunPlan, device string, minimum int64) (PlannedCase, contracts.RunCellAssignment, bool, error) {
	current, err := o.Status(ctx, run.WorkspaceID, run.RunID)
	if err != nil {
		return PlannedCase{}, contracts.RunCellAssignment{}, false, err
	}
	if current.CancelRequested || contains(current.CancelledDeviceIDs, device) {
		return PlannedCase{}, contracts.RunCellAssignment{}, false, nil
	}
	for _, cell := range plan.Cells {
		assignment, exists := assignmentFor(current, cell.CellID)
		if !exists {
			return PlannedCase{}, assignment, false, errors.New("RUN_ASSIGNMENT_CELL_INVALID")
		}
		if cell.Applicable && assignment.DeviceID == device && assignment.State == "pending" && len(assignment.AttemptIDs) == 0 && assignment.AssignmentRevision > minimum {
			return cell, assignment, true, nil
		}
	}
	return PlannedCase{}, contracts.RunCellAssignment{}, false, nil
}

func (o *Orchestrator) finishRunCell(ctx context.Context, run contracts.Run, cellID, device string) error {
	current, err := o.Status(context.WithoutCancel(ctx), run.WorkspaceID, run.RunID)
	if err != nil {
		return err
	}
	assignment, exists := assignmentFor(current, cellID)
	if !exists {
		return errors.New("RUN_ASSIGNMENT_CELL_INVALID")
	}
	if len(assignment.AttemptIDs) == 0 || assignment.DeviceID != device {
		return nil
	}
	_, err = o.transitionRun(context.WithoutCancel(ctx), run.WorkspaceID, run.RunID, runTransition{Kind: "cell_finished", CellID: cellID, DeviceID: device})
	return err
}

// Publishing a lane and freezing its current network selection share Assign's
// mutex. No Authority or native IO occurs while this claim is locked.
func (o *Orchestrator) claimRunLane(ctx context.Context, run contracts.Run, device string, minimum int64) (contracts.Run, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	current, err := o.Status(ctx, run.WorkspaceID, run.RunID)
	if err != nil {
		return current, false, err
	}
	if current.SealedAt != "" || current.CancelRequested || contains(current.CancelledDeviceIDs, device) {
		return current, false, nil
	}
	if _, exists := o.assignmentLanes.Load(run.RunID + "/" + device); exists {
		return current, false, nil
	}
	for _, cell := range current.Assignments {
		if cell.State == "pending" && cell.DeviceID == device && len(cell.AttemptIDs) == 0 && cell.AssignmentRevision > minimum {
			o.assignmentLanes.Store(run.RunID+"/"+device, true)
			return current, true, nil
		}
	}
	return current, false, nil
}
