package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
	"errors"
)

func (o *Orchestrator) transitionRun(ctx context.Context, workspace, id string, event lifecycle.RunEvent) (contracts.Run, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var r contracts.Run
	revision, err := o.Store.Get(ctx, "run", id, &r)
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
	return r, o.Store.Batch(ctx, docs, "run."+event.Kind, id, map[string]any{"deviceId": event.DeviceID, "attemptId": event.Attempt.AttemptID})
}
func (o *Orchestrator) registerAttempt(ctx context.Context, r contracts.Run, a contracts.Attempt) error {
	_, err := o.transitionRun(ctx, r.WorkspaceID, r.RunID, lifecycle.RunEvent{Kind: "register_attempt", DeviceID: a.DeviceID, Attempt: a})
	return err
}
func failedAttempt(a contracts.Attempt, reason string) contracts.Attempt {
	a.SealedAt = ""
	a.Lifecycle = "host_interrupted"
	a.EvidenceComplete = false
	a.Verdict = contracts.Verdict{Headline: "undetermined", ExitCode: 2, Reasons: []string{reason}, Flags: []string{}}
	return a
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
		o.deviceCancels[key] = cancel
		if current.CancelRequested || contains(current.CancelledDeviceIDs, device) {
			cancel()
		}
	}
	o.mu.Unlock()
	if err != nil {
		cancel()
		return bound, func() {}, err
	}
	return bound, func() { cancel(); o.mu.Lock(); delete(o.deviceCancels, key); o.mu.Unlock() }, nil
}
