package orchestrator

import (
	"context"
	"errors"
	"sync"

	"dev.vilox/engine/internal/rundir"
)

// runStepState is in-memory only. The pause lives as long as this Engine
// process; a restart releases every waiting step.
type runStepState struct {
	mu     sync.Mutex
	paused bool
	resume chan struct{}
	next   chan struct{}
}

func (o *Orchestrator) stepState(runID string) *runStepState {
	value, _ := o.runSteps.LoadOrStore(runID, &runStepState{})
	return value.(*runStepState)
}

// RunStep pauses a live run or advances it by one step.
func (o *Orchestrator) RunStep(ctx context.Context, workspace, runID, action string) (map[string]any, error) {
	w, err := o.workspaceRecord(ctx, workspace)
	if err != nil {
		return nil, err
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return nil, err
	}
	if terminalRunStatus(run.Record().Status) {
		return nil, errors.New("RUN_NOT_RUNNING")
	}
	state := o.stepState(runID)
	state.mu.Lock()
	switch action {
	case "pause":
		if !state.paused {
			state.paused = true
			state.resume = make(chan struct{})
			state.next = make(chan struct{}, 64)
		}
	case "continue":
		if state.paused {
			state.paused = false
			close(state.resume)
			state.resume = nil
			state.next = nil
		}
	case "next":
		if state.paused {
			select {
			case state.next <- struct{}{}:
			default:
			}
		}
	default:
		state.mu.Unlock()
		return nil, errors.New("RUN_STEP_ACTION_INVALID")
	}
	paused := state.paused
	state.mu.Unlock()
	return map[string]any{"runId": runID, "enabled": true, "paused": paused, "checkpoints": []any{}}, nil
}

// waitRunStep blocks before one worker operation while the run is paused.
// Continue releases every waiter; next releases one waiter and keeps pausing.
func (o *Orchestrator) waitRunStep(ctx context.Context, runID string) error {
	state := o.stepState(runID)
	state.mu.Lock()
	if !state.paused {
		state.mu.Unlock()
		return nil
	}
	resume, next := state.resume, state.next
	state.mu.Unlock()
	select {
	case <-resume:
		return nil
	case <-next:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (o *Orchestrator) dropRunStep(runID string) {
	value, ok := o.runSteps.LoadAndDelete(runID)
	if !ok {
		return
	}
	state := value.(*runStepState)
	state.mu.Lock()
	if state.paused && state.resume != nil {
		close(state.resume)
	}
	state.paused = false
	state.resume = nil
	state.next = nil
	state.mu.Unlock()
}
