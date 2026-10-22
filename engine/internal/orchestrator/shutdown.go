package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/store"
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
	cancel    context.CancelFunc
}

// Admission itself belongs to the same run owner. Shutdown can cancel a slow
// preflight, and a queued receipt can never exist outside the drain inventory.
func (o *Orchestrator) admitRun(caller context.Context, workspace, id string) (context.Context, context.Context, func(), error) {
	o.runMu.Lock()
	defer o.runMu.Unlock()
	if o.closing {
		return nil, nil, nil, ErrStopping
	}
	runCtx, cancel := context.WithCancel(context.Background())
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
			cancel()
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
	cancels := make([]context.CancelFunc, 0, len(o.active))
	for id, run := range o.active {
		o.closingRuns[id] = run
		cancels = append(cancels, run.cancel)
	}
	if len(o.active) == 0 {
		close(o.drained)
	}
	o.runMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// Close cancels admitted owners through the existing cancellation path, then
// waits for their execution, accepted handlers, closure receipts and reports.
// A caller timeout leaves the inventory and unknown inputs intact for recovery.
func (o *Orchestrator) Close(ctx context.Context) error {
	o.StopAdmission()
	o.shutdownOnce.Do(func() {
		o.shutdownDone = make(chan struct{})
		o.runMu.Lock()
		// Capture at the gate transition, before cancellation can finish and
		// unregister a queued run. Otherwise its failed seal could be lost.
		runs := o.closingRuns
		drained := o.drained
		o.runMu.Unlock()
		go func() {
			defer close(o.shutdownDone)
			var group sync.WaitGroup
			var mu sync.Mutex
			var result error
			for id, run := range runs {
				group.Add(1)
				go func(id string, run managedRun) {
					defer group.Done()
					_, err := o.Cancel(ctx, run.workspace, id)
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
			select {
			case <-drained:
				for id, run := range runs {
					current, err := o.Status(ctx, run.workspace, id)
					if errors.Is(err, store.ErrNotFound) {
						continue
					}
					if err != nil || current.SealedAt == "" {
						result = errors.Join(result, ErrShutdownUnresolved, errors.New("RUN_SHUTDOWN_UNSEALED"), err)
						continue
					}
					for _, resource := range current.Cleanup {
						if resource.Critical && resource.Status != "closed" && (resource.Status != "superseded" || resource.ProofRef == "") {
							result = errors.Join(result, ErrShutdownUnresolved, errors.New("RUN_SHUTDOWN_CRITICAL_RESOURCE_UNRESOLVED"))
							break
						}
					}
				}
				o.shutdownErr = result
			case <-ctx.Done():
				o.shutdownErr = errors.Join(ErrShutdownUnresolved, ctx.Err(), result)
			}
		}()
	})
	select {
	case <-o.shutdownDone:
		return o.shutdownErr
	case <-ctx.Done():
		return errors.Join(ErrShutdownUnresolved, ctx.Err())
	}
}
