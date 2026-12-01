package orchestrator

import (
	"context"
	"errors"
	"sync"

	"dev.vilox/engine/internal/store"
)

// ShutdownTimeout bounds operation drain plus native/socket cleanup.
const ShutdownTimeout = 2 * attemptOperationDrainTimeout

var ErrStopping = errors.New("ENGINE_STOPPING")
var ErrShutdownFailed = errors.New("RUN_SHUTDOWN_FAILED")

type managedRun struct {
	workspace string
	cancel    context.CancelCauseFunc
}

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

// Close cancels live runs, joins their execution goroutines, closes workers,
// and reports any run that exited without a terminal report. A process exit is
// never presented as a resumable queue.
func (o *Orchestrator) Close(ctx context.Context) error {
	o.StopAdmission()
	o.shutdownOnce.Do(func() {
		o.shutdownDone = make(chan struct{})
		o.runMu.Lock()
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
					if err == nil && current.SealedAt == "" {
						_, err = o.Cancel(owner, run.workspace, id)
					}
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
		return errors.Join(ErrShutdownFailed, ctx.Err())
	}
	o.runMu.Lock()
	runs, drained := o.closingRuns, o.drained
	o.runMu.Unlock()
	select {
	case <-drained:
	case <-ctx.Done():
		return errors.Join(ErrShutdownFailed, ctx.Err(), o.shutdownErr)
	}
	if o.Workers != nil {
		if err := o.Workers.Close(ctx); err != nil {
			return errors.Join(ErrShutdownFailed, err, o.shutdownErr)
		}
	}
	var result error
	for id, run := range runs {
		current, err := o.Status(ctx, run.workspace, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil || current.SealedAt == "" {
			result = errors.Join(result, errors.New("RUN_SHUTDOWN_UNSEALED"), err)
		}
	}
	if result != nil {
		return errors.Join(ErrShutdownFailed, result, o.shutdownErr)
	}
	return nil
}
