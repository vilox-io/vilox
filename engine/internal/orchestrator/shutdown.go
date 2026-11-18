package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"sync"
)

// ShutdownTimeout allows the existing accepted-operation drain budget followed
// by an equal bounded phase for owned device/network closure and report sealing.
// Expiration is an interrupted shutdown, never proof that a producer settled.
const ShutdownTimeout = 2 * attemptOperationDrainTimeout

var ErrStopping = errors.New("ENGINE_STOPPING")
var ErrShutdownUnresolved = errors.New("RUN_SHUTDOWN_UNRESOLVED")

type managedRun struct {
	workspace string
	cancel    context.CancelCauseFunc
}

// Admission itself belongs to the same run owner. Shutdown can cancel a slow
// preflight, and a queued receipt can never exist outside the drain inventory.
func (o *Orchestrator) admitRun(caller context.Context, workspace, id string) (context.Context, context.Context, func(), error) {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if o.closing {
		return nil, nil, nil, ErrStopping
	}
	runCtx, cancel := context.WithCancelCause(context.Background())
	admissionCtx, cancelAdmission := context.WithCancel(caller)
	stopAdmission := context.AfterFunc(runCtx, cancelAdmission)
	if o.active == nil {
		o.active = map[string]managedRun{}
	}
	o.active[id] = managedRun{workspace: workspace, cancel: cancel}
	var once sync.Once
	finish := func() {
		once.Do(func() {
			stopAdmission()
			cancelAdmission()
			cancel(nil)
			o.runMu.Lock()
			delete(o.active, id)
			if o.closing && len(o.active) == 0 {
				close(o.drained)
			}
			o.runMu.Unlock()
		})
	}
	return admissionCtx, runCtx, finish, nil
}

// StopAdmission synchronously closes the gate without waiting for any DB or
// native operation. It does not release holds or rewrite input settlement.
func (o *Orchestrator) StopAdmission() {
	o.runMu.Lock()
	if o.closing {
		o.runMu.Unlock()
		return
	}
	o.closing = true
	o.drained = make(chan struct{})
	o.closingRuns = make(map[string]managedRun, len(o.active))
	cancels := make([]context.CancelCauseFunc, 0, len(o.active))
	for id, run := range o.active {
		o.closingRuns[id] = run
		cancels = append(cancels, run.cancel)
	}
	if len(o.active) == 0 {
		close(o.drained)
	}
	o.runMu.Unlock()
	for _, cancel := range cancels {
		cancel(ErrStopping)
	}
}

// Draining belongs to the shutdown owner, not the first caller's wait.
// Every Close observes current completion facts; a caller timeout or a failed
// observation is never cached as the shutdown's terminal result.
func (o *Orchestrator) Close(ctx context.Context) error {
	o.StopAdmission()
	o.shutdownOnce.Do(func() {
		o.shutdownDone = make(chan struct{})
		o.runMu.Lock()
		// Capture at the gate transition, before cancellation can finish and
		// unregister a queued run. Otherwise its failed seal could be lost.
		runs := o.closingRuns
		o.runMu.Unlock()
		go func() {
			defer close(o.shutdownDone)
			owner, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
			defer cancel()
			var group sync.WaitGroup
			var mu sync.Mutex
			var result error
			for id, run := range runs {
				group.Add(1)
				go func(id string, run managedRun) {
					defer group.Done()
					current, err := o.Status(owner, run.workspace, id)
					if err == nil {
						if current.Kind == "exploration" || current.CancelRequested || current.SealedAt != "" {
							// An exploration has no resumable authored case queue.
							_, err = o.Cancel(owner, run.workspace, id)
						} else {
							for _, device := range current.DeviceIDs {
								o.stopOwnedDevice(owner, current, device)
							}
						}
					}
					// An admission canceled before publication has no persisted run.
					if errors.Is(err, store.ErrNotFound) {
						return
					}
					mu.Lock()
					result = errors.Join(result, err)
					mu.Unlock()
				}(id, run)
			}
			group.Wait()
			o.shutdownErr = result
		}()
	})
	select {
	case <-o.shutdownDone:
	case <-ctx.Done():
		return errors.Join(ErrShutdownUnresolved, ctx.Err())
	}
	o.runMu.Lock()
	runs, drained := o.closingRuns, o.drained
	o.runMu.Unlock()
	select {
	case <-drained:
	case <-ctx.Done():
		return errors.Join(ErrShutdownUnresolved, ctx.Err(), o.shutdownErr)
	}
	if o.Workers != nil {
		if err := o.Workers.Close(ctx); err != nil {
			return errors.Join(ErrShutdownUnresolved, err, o.shutdownErr)
		}
	}
	var result error
	for id, run := range runs {
		current, err := o.Status(ctx, run.workspace, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil || current.SealedAt == "" && !contracts.RunParkedForEngineStop(current) {
			result = errors.Join(result, errors.New("RUN_SHUTDOWN_UNSEALED"), err)
			continue
		}
		result = errors.Join(result, o.checkShutdownResources(ctx, current))
	}
	if result != nil {
		return errors.Join(ErrShutdownUnresolved, result, o.shutdownErr)
	}
	// A cancellation error is diagnostic until current closure facts establish
	// completion. Returning it forever would discard later exact-owner recovery.
	return nil
}

// No process is resumed from a saved stack. The original attempts must have
// terminal records; only cells that have never acquired an attempt are parked.
func (o *Orchestrator) parkRunForEngineStop(ctx context.Context, run contracts.Run, revision int64) (bool, error) {
	if run.CancelRequested {
		return false, nil
	}
	pending := false
	for _, cell := range run.Assignments {
		if cell.State == "started" {
			return false, errors.New("RUN_SHUTDOWN_UNSEALED")
		}
		pending = pending || (cell.State == "pending" && len(cell.AttemptIDs) == 0)
	}
	if !pending {
		return false, nil
	}
	for _, id := range run.AttemptIDs {
		var attempt contracts.Attempt
		if _, err := o.Store.GetInWorkspace(ctx, "attempt", id, run.WorkspaceID, &attempt); err != nil {
			return false, err
		}
		if attempt.AttemptID != id || attempt.RunID != run.RunID || attempt.SealedAt == "" {
			return false, errors.New("RUN_SHUTDOWN_UNSEALED")
		}
	}
	run.AssignmentRevision++
	for i := range run.Assignments {
		cell := &run.Assignments[i]
		if cell.State == "pending" {
			cell.DeviceID = ""
			cell.AssignmentRevision = run.AssignmentRevision
			cell.Reason = contracts.EngineStoppedBeforeStart
		}
	}
	run.Lifecycle = "waiting_for_devices"
	if !contracts.RunParkedForEngineStop(run) {
		return false, errors.New("RUN_SHUTDOWN_UNSEALED")
	}
	return true, o.Store.Batch(ctx, []store.Doc{{Kind: "run", ID: run.RunID, Workspace: run.WorkspaceID, Expected: &revision, Value: run}},
		"run.parked", run.RunID, map[string]any{"assignmentRevision": run.AssignmentRevision})
}

func shutdownResourceClosed(resource contracts.ResourceClosure) bool {
	return resource.Status == "closed" || resource.Status == "superseded" && resource.ProofRef != ""
}

func (o *Orchestrator) checkShutdownResources(ctx context.Context, run contracts.Run) error {
	owners := append([]string{run.RunID}, run.AttemptIDs...)
	rows, err := o.Store.ListOwned(ctx, "closure", run.WorkspaceID, owners...)
	if err != nil {
		return err
	}
	live := make(map[string]contracts.ResourceClosure, len(rows))
	retained := map[string]bool{}
	for _, raw := range rows {
		var resource contracts.ResourceClosure
		if err := json.Unmarshal(raw, &resource); err != nil {
			return err
		}
		live[resource.ResourceID] = resource
		if resource.Critical && !shutdownResourceClosed(resource) {
			if o.Authority == nil {
				return errors.New("RUN_SHUTDOWN_CRITICAL_RESOURCE_UNRESOLVED")
			}
			keep, err := o.Authority.CanRetainParkedRunHold(ctx, run, resource)
			if err != nil || !keep {
				return errors.Join(errors.New("RUN_SHUTDOWN_CRITICAL_RESOURCE_UNRESOLVED"), err)
			}
			retained[resource.ResourceID] = true
		}
	}
	for _, historical := range run.Cleanup {
		if !historical.Critical || shutdownResourceClosed(historical) {
			continue
		}
		current, ok := live[historical.ResourceID]
		if !ok || current.Kind != historical.Kind || current.OwnerID != historical.OwnerID || current.OwnerScope != historical.OwnerScope || current.DeviceID != historical.DeviceID || !current.Critical ||
			(!retained[current.ResourceID] && (current.ProofRef == "" || !shutdownResourceClosed(current))) {
			return errors.New("RUN_SHUTDOWN_CRITICAL_RESOURCE_UNRESOLVED")
		}
	}
	return nil
}
