package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"slices"
	"sync"
)

type runTransition struct {
	Kind     string
	DeviceID string
	Attempt  contracts.Attempt
	CellID   string
	Failure  contracts.RunDeviceFailure
}

func runLifecycle(r contracts.Run) string {
	if r.CancelRequested || r.Lifecycle == "cancelled" {
		return "cancelled"
	}
	if r.SealedAt == "" {
		return "running"
	}
	switch r.Verdict.Headline {
	case "pass", "explored", "flaky":
		return "passed"
	default:
		return "failed"
	}
}

func attemptLifecycle(a contracts.Attempt) string {
	if a.Lifecycle == "cancelled" {
		return "cancelled"
	}
	switch a.Verdict.Headline {
	case "pass", "explored", "flaky":
		return "passed"
	default:
		return "failed"
	}
}

// applyRunTransition keeps only the live ownership and attempt registration
// facts. Waiting, recovery and closure states are not run outcomes.
func applyRunTransition(r contracts.Run, event runTransition) (contracts.Run, error) {
	if r.SealedAt != "" {
		if event.Kind == "cancel" || event.Kind == "cancel_device" {
			return r, nil
		}
		return r, errors.New("RUN_SEALED")
	}
	selected := slices.Contains(r.DeviceIDs, event.DeviceID)
	switch event.Kind {
	case "start", "cell_finished":
		if event.Kind == "cell_finished" {
			found := false
			for i := range r.Assignments {
				cell := &r.Assignments[i]
				if cell.CellID != event.CellID {
					continue
				}
				if cell.DeviceID != event.DeviceID || len(cell.AttemptIDs) == 0 {
					return r, errors.New("RUN_CELL_ATTEMPT_REQUIRED")
				}
				cell.State = "finished"
				found = true
				break
			}
			if !found {
				return r, errors.New("RUN_CELL_NOT_FOUND")
			}
		}
		if !r.CancelRequested {
			r.Lifecycle = "running"
		}
	case "cancel":
		for i := range r.Assignments {
			if r.Assignments[i].State == "pending" && len(r.Assignments[i].AttemptIDs) == 0 {
				r.Assignments[i].State = "not_run"
				r.Assignments[i].Reason = "cancelled_before_start"
			}
		}
		r.CancelRequested = true
		r.Lifecycle = "cancelled"
	case "cancel_device":
		if !selected {
			return r, errors.New("DEVICE_NOT_IN_RUN")
		}
		if slices.Contains(r.CancelledDeviceIDs, event.DeviceID) {
			return r, nil
		}
		r.CancelledDeviceIDs = append(append([]string{}, r.CancelledDeviceIDs...), event.DeviceID)
		for i := range r.Assignments {
			cell := &r.Assignments[i]
			if cell.DeviceID == event.DeviceID && len(cell.AttemptIDs) == 0 && cell.State == "pending" {
				cell.AssignmentRevision = r.AssignmentRevision + 1
				cell.DeviceID = ""
				cell.Reason = "device_cancelled_before_start"
			}
		}
		r.AssignmentRevision++
		if !r.CancelRequested {
			r.Lifecycle = "running"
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
		if r.CancelRequested || slices.Contains(r.CancelledDeviceIDs, event.DeviceID) {
			return r, errors.New("RUN_CANCELLED")
		}
		if slices.Contains(r.AttemptIDs, event.Attempt.AttemptID) {
			return r, errors.New("ATTEMPT_ALREADY_REGISTERED")
		}
		found := false
		for i := range r.Assignments {
			cell := &r.Assignments[i]
			if cell.CellID != event.Attempt.CellID {
				continue
			}
			if cell.DeviceID != event.DeviceID || cell.AssignmentRevision != event.Attempt.AssignmentRevision || (cell.State != "pending" && cell.State != "started") {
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
	r.Lifecycle = runLifecycle(r)
	return r, nil
}

func (o *Orchestrator) transitionRun(ctx context.Context, workspace, id string, event runTransition) (contracts.Run, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	r, revision, err := o.storedRun(ctx, workspace, id)
	if err != nil {
		return r, err
	}
	if r.WorkspaceID != workspace {
		return r, errors.New("FORBIDDEN")
	}
	r, err = applyRunTransition(r, event)
	if err != nil {
		return r, err
	}
	docs := []store.Doc{{Kind: "run", ID: id, Workspace: workspace, Value: r, Expected: &revision}}
	if event.Kind == "register_attempt" {
		docs = append(docs, store.Doc{Kind: "attempt", ID: event.Attempt.AttemptID, Workspace: workspace, Value: event.Attempt})
	}
	cellID := event.CellID
	if cellID == "" {
		cellID = event.Attempt.CellID
	}
	return r, o.Store.Batch(ctx, docs, "run."+event.Kind, id, map[string]any{"deviceId": event.DeviceID, "attemptId": event.Attempt.AttemptID, "cellId": cellID, "assignmentRevision": r.AssignmentRevision})
}
func (o *Orchestrator) registerAttempt(ctx context.Context, r contracts.Run, a contracts.Attempt) error {
	_, err := o.transitionRun(ctx, r.WorkspaceID, r.RunID, runTransition{Kind: "register_attempt", DeviceID: a.DeviceID, Attempt: a})
	return err
}

func (o *Orchestrator) recordRunDeviceFailure(ctx context.Context, r contracts.Run, device, stage string, cause error) error {
	failure := contracts.RunDeviceFailure{DeviceID: device, Stage: stage, Code: cause.Error(),
		Causes: providers.FailureCodes(cause), At: store.Now()}
	_, err := o.transitionRun(context.WithoutCancel(ctx), r.WorkspaceID, r.RunID,
		runTransition{Kind: "device_failed", DeviceID: device, Failure: failure})
	return err
}
func failedAttempt(a contracts.Attempt, reason string) contracts.Attempt {
	a.SealedAt = ""
	a.Lifecycle = "failed"
	a.EvidenceComplete = false
	a.Verdict = contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{reason}, Flags: []string{}}
	return a
}

type deviceExecution struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Device cancellation is linked under the same lock as cancellation transitions;
// a failed read cancels execution instead of manufacturing an empty run snapshot.
func (o *Orchestrator) deviceExecutionContext(ctx context.Context, r contracts.Run, device string) (context.Context, func(), error) {
	bound, cancel := context.WithCancel(ctx)
	key := r.RunID + "/" + device
	o.mu.Lock()
	current, err := o.Status(ctx, r.WorkspaceID, r.RunID)
	if err == nil {
		err = o.Store.DispatchError()
	}
	if err == nil {
		if o.deviceExecutions == nil {
			o.deviceExecutions = map[string]*deviceExecution{}
		}
		if o.deviceExecutions[key] != nil {
			err = errors.New("DEVICE_EXECUTION_ALREADY_RUNNING")
		}
		if current.CancelRequested || contains(current.CancelledDeviceIDs, device) {
			cancel()
		}
	}
	execution := &deviceExecution{cancel: cancel, done: make(chan struct{})}
	if err == nil {
		o.deviceExecutions[key] = execution
	}
	o.mu.Unlock()
	if err != nil {
		cancel()
		return bound, func() {}, err
	}
	var once sync.Once
	return bound, func() {
		once.Do(func() {
			cancel()
			o.mu.Lock()
			if o.deviceExecutions[key] == execution {
				delete(o.deviceExecutions, key)
			}
			close(execution.done)
			o.mu.Unlock()
		})
	}, nil
}

func (o *Orchestrator) waitDeviceExecution(ctx context.Context, run, device string) error {
	o.mu.Lock()
	execution := o.deviceExecutions[run+"/"+device]
	o.mu.Unlock()
	if execution == nil {
		return nil
	}
	select {
	case <-execution.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
