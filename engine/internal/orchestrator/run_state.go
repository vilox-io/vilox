package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"sync"
)

func (o *Orchestrator) transitionRun(ctx context.Context, workspace, id string, event lifecycle.RunEvent) (contracts.Run, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	r, revision, err := o.storedRun(ctx, workspace, id)
	if err != nil {
		return r, err
	}
	if r.WorkspaceID != workspace {
		return r, errors.New("FORBIDDEN")
	}
	r, err = lifecycle.ApplyRun(r, event)
	if err != nil {
		return r, err
	}
	docs := []store.Doc{{Kind: "run", ID: id, Workspace: workspace, Value: r, Expected: &revision}}
	if event.Kind == "register_attempt" {
		docs = append(docs, store.Doc{Kind: "attempt", ID: event.Attempt.AttemptID, Workspace: workspace, Value: event.Attempt})
		resource := lifecycle.AttemptOperationsResource(event.Attempt)
		docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource})
	}
	cellID := event.CellID
	if cellID == "" {
		cellID = event.Attempt.CellID
	}
	return r, o.Store.Batch(ctx, docs, "run."+event.Kind, id, map[string]any{"deviceId": event.DeviceID, "attemptId": event.Attempt.AttemptID, "cellId": cellID, "assignmentRevision": r.AssignmentRevision})
}
func (o *Orchestrator) registerAttempt(ctx context.Context, r contracts.Run, a contracts.Attempt) error {
	_, err := o.transitionRun(ctx, r.WorkspaceID, r.RunID, lifecycle.RunEvent{Kind: "register_attempt", DeviceID: a.DeviceID, Attempt: a})
	return err
}

func (o *Orchestrator) recordRunDeviceFailure(ctx context.Context, r contracts.Run, device, stage string, cause error) error {
	failure := contracts.RunDeviceFailure{DeviceID: device, Stage: stage, Code: cause.Error(),
		Causes: providers.FailureCodes(cause), At: store.Now()}
	_, err := o.transitionRun(context.WithoutCancel(ctx), r.WorkspaceID, r.RunID,
		lifecycle.RunEvent{Kind: "device_failed", DeviceID: device, Failure: failure})
	return err
}
func failedAttempt(a contracts.Attempt, reason string) contracts.Attempt {
	a.SealedAt = ""
	a.Lifecycle = "host_interrupted"
	a.EvidenceComplete = false
	a.Verdict = contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{reason}, Flags: []string{}}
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
