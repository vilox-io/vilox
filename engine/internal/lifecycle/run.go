package lifecycle

import (
	"dev.vilox/engine/internal/contracts"
	"errors"
	"slices"
)

type RunEvent struct {
	Kind     string
	DeviceID string
	Attempt  contracts.Attempt
	State    string
	CellID   string
	Failure  contracts.RunDeviceFailure
}

// ApplyRun is the only live run transition model. Cancellation is monotonic and
// attempt registration is part of the same transaction as the attempt document.
func ApplyRun(r contracts.Run, event RunEvent) (contracts.Run, error) {
	if r.SealedAt != "" {
		if event.Kind == "cancel" || event.Kind == "cancel_device" || event.Kind == "stop_device_for_recovery" {
			return r, nil
		}
		return r, errors.New("RUN_SEALED")
	}
	selected := false
	for _, id := range r.DeviceIDs {
		if id == event.DeviceID {
			selected = true
		}
	}
	switch event.Kind {
	case "assignment_state":
		if event.State != "running" && event.State != "waiting_for_devices" {
			return r, errors.New("RUN_ASSIGNMENT_STATE_INVALID")
		}
		if !r.CancelRequested {
			r.Lifecycle = event.State
		}
	case "start":
		if !r.CancelRequested {
			r.Lifecycle = "running"
		}
	case "cell_finished":
		found := false
		for i := range r.Assignments {
			if r.Assignments[i].CellID == event.CellID {
				if r.Assignments[i].DeviceID != event.DeviceID || len(r.Assignments[i].AttemptIDs) == 0 {
					return r, errors.New("RUN_CELL_ATTEMPT_REQUIRED")
				}
				r.Assignments[i].State = "finished"
				found = true
				break
			}
		}
		if !found {
			return r, errors.New("RUN_CELL_NOT_FOUND")
		}
	case "cancel":
		for i := range r.Assignments {
			if r.Assignments[i].State == "pending" && len(r.Assignments[i].AttemptIDs) == 0 {
				r.Assignments[i].State = "not_run"
				r.Assignments[i].Reason = "cancelled_before_start"
			}
		}
		r.CancelRequested = true
		r.Lifecycle = "stopping"
	case "cancel_device", "stop_device_for_recovery":
		if !selected {
			return r, errors.New("DEVICE_NOT_IN_RUN")
		}
		keepAssignment := event.Kind == "stop_device_for_recovery"
		stopped := slices.Contains(r.CancelledDeviceIDs, event.DeviceID)
		if stopped && keepAssignment {
			return r, nil
		}
		// The old execution lane cannot accept work in either case. Only an
		// explicit cancellation returns its untouched cells to the unassigned pool.
		if !stopped {
			r.CancelledDeviceIDs = append(append([]string{}, r.CancelledDeviceIDs...), event.DeviceID)
		}
		changed := false
		for i := range r.Assignments {
			if r.Assignments[i].DeviceID == event.DeviceID && len(r.Assignments[i].AttemptIDs) == 0 && r.Assignments[i].State == "pending" {
				changed = true
				r.Assignments[i].AssignmentRevision = r.AssignmentRevision + 1
				if keepAssignment {
					r.Assignments[i].Reason = contracts.DeviceStoppedForRecovery
				} else {
					r.Assignments[i].DeviceID = ""
					r.Assignments[i].Reason = "device_cancelled_before_start"
				}
			}
		}
		if !stopped || changed {
			r.AssignmentRevision++
		}
	case "device_failed":
		if !selected || event.Failure.DeviceID != event.DeviceID || contracts.Validate("RunDeviceFailure", event.Failure) != nil {
			return r, errors.New("RUN_DEVICE_FAILURE_INVALID")
		}
		failure := event.Failure
		failure.Causes = append([]string{}, failure.Causes...)
		r.DeviceFailures = append(append([]contracts.RunDeviceFailure{}, r.DeviceFailures...), failure)
	case "register_attempt":
		if !selected || event.Attempt.RunID != r.RunID || event.Attempt.DefinitionHash != r.DefinitionHash || event.Attempt.DeviceID != event.DeviceID {
			return r, errors.New("ATTEMPT_RUN_IDENTITY_MISMATCH")
		}
		if r.CancelRequested {
			return r, errors.New("RUN_CANCELLED")
		}
		for _, id := range r.CancelledDeviceIDs {
			if id == event.DeviceID {
				return r, errors.New("RUN_DEVICE_CANCELLED")
			}
		}
		for _, id := range r.AttemptIDs {
			if id == event.Attempt.AttemptID {
				return r, errors.New("ATTEMPT_ALREADY_REGISTERED")
			}
		}
		found := false
		for i := range r.Assignments {
			cell := &r.Assignments[i]
			if cell.CellID != event.Attempt.CellID {
				continue
			}
			if cell.DeviceID != event.DeviceID || cell.AssignmentRevision != event.Attempt.AssignmentRevision || cell.Reason == contracts.DeviceStoppedForRecovery || (cell.State != "pending" && cell.State != "started") {
				return r, errors.New("RUN_ASSIGNMENT_CHANGED")
			}
			if len(cell.AttemptIDs) > 0 {
				if event.Attempt.Index != int64(len(cell.AttemptIDs)) {
					return r, errors.New("RUN_CELL_ATTEMPT_CHAIN_INVALID")
				}
				if r.Kind == "qualification" {
					if event.Attempt.PreviousAttemptID != "" || event.Attempt.RetryReason != "" {
						return r, errors.New("RUN_CELL_ATTEMPT_CHAIN_INVALID")
					}
				} else if event.Attempt.PreviousAttemptID != cell.AttemptIDs[len(cell.AttemptIDs)-1] {
					return r, errors.New("RUN_CELL_ATTEMPT_CHAIN_INVALID")
				}
			}
			if len(cell.AttemptIDs) == 0 && (event.Attempt.PreviousAttemptID != "" || event.Attempt.Index != 0) {
				return r, errors.New("RUN_CELL_ATTEMPT_CHAIN_INVALID")
			}
			cell.State = "started"
			cell.Reason = ""
			cell.AttemptIDs = append(append([]string{}, cell.AttemptIDs...), event.Attempt.AttemptID)
			found = true
			break
		}
		if !found {
			return r, errors.New("RUN_CELL_NOT_FOUND")
		}
		r.AttemptIDs = append(append([]string{}, r.AttemptIDs...), event.Attempt.AttemptID)
	default:
		return r, errors.New("UNKNOWN_RUN_TRANSITION")
	}
	return r, nil
}
