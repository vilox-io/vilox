package orchestrator

import (
	"context"
	"errors"
	"time"
)

// ShutdownTimeout bounds live run cancellation plus native/socket cleanup.
const ShutdownTimeout = 12 * time.Minute

var ErrStopping = errors.New("ENGINE_STOPPING")

func (o *Orchestrator) StopAdmission() {
	o.runMu.Lock()
	if o.closing {
		o.runMu.Unlock()
		return
	}
	o.closing = true
	runs := []*fileRun{}
	o.fileRuns.Range(func(_, value any) bool {
		runs = append(runs, value.(*fileRun))
		return true
	})
	o.runMu.Unlock()
	for _, run := range runs {
		_ = o.CancelFileRun(context.Background(), run.workspace, run.run.ID())
	}
}

// Close cancels live runs, drains device queues and closes workers.
func (o *Orchestrator) Close(ctx context.Context) error {
	o.StopAdmission()
	o.closeDeviceQueues()
	if o.Workers != nil {
		return o.Workers.Close(ctx)
	}
	return nil
}
