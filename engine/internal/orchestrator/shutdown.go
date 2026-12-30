package orchestrator

import (
	"context"
	"errors"
	"time"
)

// ShutdownTimeout bounds live run cancellation plus native/socket cleanup.
const ShutdownTimeout = 12 * time.Minute

var ErrStopping = errors.New("ENGINE_STOPPING")
var ErrHandover = errors.New("ENGINE_UPDATE_HANDOVER")

// A handover can be abandoned. Only StopAdmission cancels existing runs.
func (o *Orchestrator) SetHandover(frozen bool) {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	o.handover = frozen
}

func (o *Orchestrator) AdmissionFrozen() bool {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	return o.handover
}

func (o *Orchestrator) RunsIdle() bool {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	return !o.closing && !o.runsBusyLocked("")
}

func (o *Orchestrator) StopAdmission() {
	o.runMu.Lock()
	if o.closing {
		o.runMu.Unlock()
		return
	}
	o.closing = true
	runs := []*fileRun{}
	o.fileRuns.Range(func(_, value any) bool {
		run := value.(*fileRun)
		run.cancel(ErrStopping)
		runs = append(runs, run)
		return true
	})
	o.runMu.Unlock()
	for _, run := range runs {
		o.cancelQueuedCells(run)
	}
}

// Close cancels live runs, drains device queues and closes workers.
func (o *Orchestrator) Close(ctx context.Context) error {
	o.StopAdmission()
	o.pluginProcesses.Close()
	o.closeDeviceQueues()
	if o.Workers != nil {
		return o.Workers.Close(ctx)
	}
	return nil
}
