package orchestrator

import (
	"context"
	"errors"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

type debugAttemptKey struct{ run, attempt string }
type debugMode struct{ mode, checkpoint, device string }
type debugGate struct {
	record            contracts.DebugCheckpoint
	device            string
	ctx               context.Context
	release, stop     chan struct{}
	released, stopped bool
}
type debugState struct {
	mu    sync.Mutex
	gates map[string]*debugGate
	modes map[debugAttemptKey]debugMode
}

func (o *Orchestrator) debugRunAttempt(ctx context.Context, workspace, runID, attemptID string) (contracts.Run, contracts.Attempt, error) {
	var run contracts.Run
	var attempt contracts.Attempt
	if _, err := o.Store.GetInWorkspace(ctx, "run", runID, workspace, &run); err != nil {
		return run, attempt, err
	}
	if run.RunID != runID || run.WorkspaceID != workspace {
		return run, attempt, errors.New("FORBIDDEN")
	}
	if attemptID != "" {
		if _, err := o.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &attempt); err != nil {
			return run, attempt, err
		}
		if attempt.AttemptID != attemptID || attempt.RunID != runID || !contains(run.AttemptIDs, attemptID) {
			return run, attempt, errors.New("FORBIDDEN")
		}
	}
	return run, attempt, nil
}

func debugAttemptClosed(run contracts.Run, attempt contracts.Attempt) bool {
	return run.CancelRequested || run.SealedAt != "" || attempt.SealedAt != "" || contains(run.CancelledDeviceIDs, attempt.DeviceID)
}

// DebugCheckpoint is a gate before an SDK operation, never an execution of that
// operation. A cancellation path can only reject admission, never allow it.
func (o *Orchestrator) DebugCheckpoint(ctx context.Context, workspace, attemptID string, params map[string]any) (reply contracts.DebugCheckpointReply, result error) {
	var requested contracts.AttemptDebugCheckpointParams
	if err := decodeOperationParams(params, &requested); err != nil {
		return reply, err
	}
	if err := contracts.Validate("AttemptDebugCheckpointParams", requested); err != nil {
		return reply, err
	}
	if requested.Operation == "debug.checkpoint" {
		return reply, errors.New("DEBUG_RECURSIVE_CHECKPOINT")
	}
	var attempt contracts.Attempt
	if _, err := o.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &attempt); err != nil {
		return reply, err
	}
	run, _, err := o.debugRunAttempt(ctx, workspace, attempt.RunID, attemptID)
	if err != nil {
		return reply, err
	}
	if !run.Debug {
		return reply, errors.New("DEBUG_NOT_ENABLED")
	}
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	if debugAttemptClosed(run, attempt) {
		return reply, errors.New("DEBUG_RUN_CLOSED")
	}
	key := debugAttemptKey{run.RunID, attemptID}
	o.debug.mu.Lock()
	if o.debug.gates == nil {
		o.debug.gates = map[string]*debugGate{}
		o.debug.modes = map[debugAttemptKey]debugMode{}
	}
	var latest contracts.Run
	runRevision, err := o.Store.GetInWorkspace(ctx, "run", run.RunID, workspace, &latest)
	if err != nil {
		o.debug.mu.Unlock()
		return reply, err
	}
	if debugAttemptClosed(latest, attempt) {
		o.debug.mu.Unlock()
		return reply, errors.New("DEBUG_RUN_CLOSED")
	}
	if mode := o.debug.modes[key]; mode.mode == "continue" {
		o.debug.mu.Unlock()
		return contracts.DebugCheckpointReply{CheckpointID: mode.checkpoint, Mode: "continue", Allowed: true}, nil
	}
	for _, existing := range o.debug.gates {
		if existing.record.AttemptID == attemptID {
			o.debug.mu.Unlock()
			return reply, errors.New("DEBUG_CHECKPOINT_ALREADY_PAUSED")
		}
	}
	record := contracts.DebugCheckpoint{RunID: run.RunID, AttemptID: attemptID, CheckpointID: store.ID("checkpoint"), Operation: requested.Operation, Params: requested.Params, Status: "paused", Mode: "step", CreatedAt: store.Now()}
	gate := &debugGate{record: record, device: attempt.DeviceID, ctx: ctx, release: make(chan struct{}), stop: make(chan struct{})}
	if err := o.Store.Batch(ctx, []store.Doc{{Kind: "debug_checkpoint", ID: attemptID, Workspace: workspace, Value: record}, {Kind: "run", ID: run.RunID, Workspace: workspace, Expected: &runRevision, ReadOnly: true}}, "debug.paused", record.CheckpointID, map[string]any{"runId": record.RunID, "attemptId": record.AttemptID, "checkpointId": record.CheckpointID}); err != nil {
		o.debug.mu.Unlock()
		return reply, err
	}
	o.debug.gates[record.CheckpointID] = gate
	o.debug.mu.Unlock()
	defer func() {
		o.debug.mu.Lock()
		delete(o.debug.gates, record.CheckpointID)
		o.debug.mu.Unlock()
		if result == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var current contracts.DebugCheckpoint
		revision, err := o.Store.GetInWorkspace(cleanup, "debug_checkpoint", attemptID, workspace, &current)
		if err != nil {
			result = errors.Join(result, err)
			return
		}
		if current.CheckpointID != record.CheckpointID || current.Status != "paused" {
			return
		}
		current.Status = "cancelled"
		current.FinishedAt = store.Now()
		result = errors.Join(result, o.Store.Batch(cleanup, []store.Doc{{Kind: "debug_checkpoint", ID: attemptID, Workspace: workspace, Value: current, Expected: &revision}}, "debug.cancelled", record.CheckpointID, map[string]any{"runId": record.RunID, "attemptId": record.AttemptID, "checkpointId": record.CheckpointID}))
	}()
	select {
	case <-ctx.Done():
		return reply, ctx.Err()
	case <-gate.stop:
		return reply, context.Canceled
	case <-gate.release:
		if err := ctx.Err(); err != nil {
			return reply, err
		}
		o.debug.mu.Lock()
		mode, stopped := gate.record.Mode, gate.stopped
		o.debug.mu.Unlock()
		if stopped {
			return reply, context.Canceled
		}
		latest, currentAttempt, err := o.debugRunAttempt(ctx, workspace, run.RunID, attemptID)
		if err != nil {
			return reply, err
		}
		if debugAttemptClosed(latest, currentAttempt) {
			return reply, errors.New("DEBUG_RUN_CLOSED")
		}
		return contracts.DebugCheckpointReply{CheckpointID: record.CheckpointID, Mode: mode, Allowed: true}, nil
	}
}

func (o *Orchestrator) DebugStatus(ctx context.Context, workspace, runID string) (contracts.DebugStatus, error) {
	run, _, err := o.debugRunAttempt(ctx, workspace, runID, "")
	if err != nil {
		return contracts.DebugStatus{}, err
	}
	status := contracts.DebugStatus{RunID: runID, Enabled: run.Debug, Checkpoints: []contracts.DebugCheckpoint{}}
	o.debug.mu.Lock()
	defer o.debug.mu.Unlock()
	for _, attemptID := range run.AttemptIDs {
		var checkpoint contracts.DebugCheckpoint
		if _, err := o.Store.GetInWorkspace(ctx, "debug_checkpoint", attemptID, workspace, &checkpoint); errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return status, err
		}
		if checkpoint.RunID != runID || checkpoint.AttemptID != attemptID {
			return status, errors.New("DEBUG_CHECKPOINT_SCOPE_MISMATCH")
		}
		if checkpoint.Status == "paused" {
			_, attempt, err := o.debugRunAttempt(ctx, workspace, runID, attemptID)
			if err != nil {
				return status, err
			}
			gate := o.debug.gates[checkpoint.CheckpointID]
			if debugAttemptClosed(run, attempt) || gate == nil || gate.stopped || gate.ctx.Err() != nil {
				checkpoint.Status = "unavailable"
			}
		}
		status.Checkpoints = append(status.Checkpoints, checkpoint)
	}
	return status, nil
}

func (o *Orchestrator) DebugResume(ctx context.Context, workspace, runID, attemptID, checkpointID, mode string) (contracts.DebugResumeResult, error) {
	result := contracts.DebugResumeResult{RunID: runID, AttemptID: attemptID, CheckpointID: checkpointID, Mode: mode}
	if mode != "step" && mode != "continue" {
		return result, errors.New("DEBUG_MODE_INVALID")
	}
	run, attempt, err := o.debugRunAttempt(ctx, workspace, runID, attemptID)
	if err != nil {
		return result, err
	}
	if !run.Debug || debugAttemptClosed(run, attempt) {
		return result, errors.New("DEBUG_RUN_CLOSED")
	}
	o.debug.mu.Lock()
	defer o.debug.mu.Unlock()
	gate := o.debug.gates[checkpointID]
	if gate == nil || gate.record.RunID != runID || gate.record.AttemptID != attemptID || gate.released || gate.stopped || gate.ctx.Err() != nil {
		return result, errors.New("DEBUG_CHECKPOINT_NOT_PAUSED")
	}
	var current contracts.DebugCheckpoint
	revision, err := o.Store.GetInWorkspace(ctx, "debug_checkpoint", attemptID, workspace, &current)
	if err != nil {
		return result, err
	}
	if current.CheckpointID != checkpointID || current.RunID != runID || current.Status != "paused" {
		return result, errors.New("DEBUG_CHECKPOINT_NOT_PAUSED")
	}
	var latest contracts.Run
	runRevision, err := o.Store.GetInWorkspace(ctx, "run", runID, workspace, &latest)
	if err != nil {
		return result, err
	}
	if debugAttemptClosed(latest, attempt) {
		return result, errors.New("DEBUG_RUN_CLOSED")
	}
	current.Status = "released"
	current.Mode = mode
	current.FinishedAt = store.Now()
	if err := o.Store.Batch(ctx, []store.Doc{{Kind: "debug_checkpoint", ID: attemptID, Workspace: workspace, Value: current, Expected: &revision}, {Kind: "run", ID: runID, Workspace: workspace, Expected: &runRevision, ReadOnly: true}}, "debug.resumed", checkpointID, map[string]any{"runId": runID, "attemptId": attemptID, "checkpointId": checkpointID, "mode": mode}); err != nil {
		return result, err
	}
	gate.record = current
	gate.released = true
	o.debug.modes[debugAttemptKey{runID, attemptID}] = debugMode{mode, checkpointID, attempt.DeviceID}
	close(gate.release)
	result.Resumed = true
	return result, nil
}

// StopDebugRun is called by cancellation/finalization before waiting for attempt
// drain. It wakes every blocked SDK gate without admitting its operation.
func (o *Orchestrator) StopDebugRun(runID string) {
	o.debug.mu.Lock()
	defer o.debug.mu.Unlock()
	for _, gate := range o.debug.gates {
		if gate.record.RunID == runID && !gate.stopped {
			gate.stopped = true
			close(gate.stop)
		}
	}
	for key := range o.debug.modes {
		if key.run == runID {
			delete(o.debug.modes, key)
		}
	}
}

// StopDebugDevice only releases the cancelled device's waiters. Other devices
// in the same run retain their own pause and continue decisions.
func (o *Orchestrator) StopDebugDevice(runID, deviceID string) {
	o.debug.mu.Lock()
	defer o.debug.mu.Unlock()
	for _, gate := range o.debug.gates {
		if gate.record.RunID == runID && gate.device == deviceID && !gate.stopped {
			gate.stopped = true
			close(gate.stop)
		}
	}
	for key, mode := range o.debug.modes {
		if key.run == runID && mode.device == deviceID {
			delete(o.debug.modes, key)
		}
	}
}
