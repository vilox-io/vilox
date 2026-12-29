package orchestrator

import (
	"context"
	"errors"
	"os"

	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func (o *Orchestrator) SetFileRunPaused(ctx context.Context, workspace, runID string, pause bool, fixedDevice string) error {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return err
	}
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if o.closing {
		return ErrStopping
	}
	if o.handover {
		return ErrHandover
	}
	state := o.fileRunState(runID)
	if state == nil {
		return errors.New("RUN_NOT_OWNED")
	}
	if state.workspace != w.WorkspaceID || state.run.Root() != w.Root {
		return os.ErrNotExist
	}
	if fixedDevice != "" {
		for _, device := range state.run.Plan().Devices {
			if device != fixedDevice {
				return errors.New("AGENT_DEVICE_SWITCH_DENIED")
			}
		}
	}
	if state.ctx.Err() != nil {
		return errors.New("RUN_NOT_ACTIVE")
	}
	if state.pause.Load() == pause {
		return nil
	}
	if err := state.run.SetPaused(pause); err != nil {
		return err
	}
	state.pause.Store(pause)
	if pause {
		state.parked = make(map[string][]*queuedCell)
		queued := o.removeQueuedRun(runID)
		for _, item := range queued {
			state.parked[item.deviceID] = append(state.parked[item.deviceID], item)
		}
		if len(queued) > 0 {
			if err := state.moveBatch(rundir.StatusQueued, rundir.PhasePaused, len(queued)); err != nil {
				return err
			}
		}
	} else {
		o.enqueueCells(state.parked)
		state.parked = nil
	}
	o.publishRunRecord(workspace, state.run.Record())
	return nil
}

// Device queues hand back only cells that never entered executeQueuedCell.
// Cancellation and parking use the same lock so a late batch cannot be stranded.
func (o *Orchestrator) parkCells(state *fileRun, deviceID, phase string, items []*queuedCell) {
	o.runMu.Lock()
	if state.ctx.Err() == nil {
		for _, item := range items {
			item.ensureCapture = nil
			item.batchLogs = nil
		}
		state.parked[deviceID] = append(state.parked[deviceID], items...)
		_ = state.moveBatch(phase, rundir.PhasePaused, len(items))
		o.runMu.Unlock()
		return
	}
	o.runMu.Unlock()
	for _, item := range items {
		o.finishStoppedCell(item, true)
	}
	_ = state.moveBatch(phase, "", len(items))
}
