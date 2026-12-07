package orchestrator

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/occupy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/rundir"
	"dev.vilox/engine/internal/workersup"
)

// fileRun coordinates one run across all device queues. remaining counts cells
// that have not yet produced their final result row.
type fileRun struct {
	o          *Orchestrator
	run        *rundir.Run
	ctx        context.Context
	cancel     context.CancelCauseFunc
	workspace  string
	devices    []string
	definition workersup.Definition
	remaining  atomic.Int32
	once       sync.Once
	cancelled  atomic.Bool
}

func (r *fileRun) cellDone() {
	if r.remaining.Add(-1) <= 0 {
		r.finalize()
	}
}

func (r *fileRun) finalize() {
	r.once.Do(func() {
		status := ""
		if r.ctx.Err() != nil || r.cancelled.Load() {
			status = rundir.StatusCancelled
		}
		_ = r.run.Finish(status)
		r.o.dropRunStep(r.run.ID())
		for _, device := range r.devices {
			r.o.appCommits.Delete(device)
		}
		r.o.Workers.ReleaseDefinition(r.definition)
		r.o.fileRuns.Delete(r.run.ID())
		r.cancel(nil)
	})
}

type queuedCell struct {
	state      *fileRun
	caseItem   rundir.Case
	test       workersup.ManifestTest
	definition workersup.Definition
	provider   providers.Provider
	deviceID   string
	collected  bool
	applicable bool
}

type deviceQueue struct {
	mu    sync.Mutex
	items []*queuedCell
	wake  chan struct{}
}

func (q *deviceQueue) push(items []*queuedCell) {
	q.mu.Lock()
	q.items = append(q.items, items...)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *deviceQueue) nextBatch(stop <-chan struct{}) []*queuedCell {
	for {
		q.mu.Lock()
		if len(q.items) == 0 {
			q.mu.Unlock()
			select {
			case <-q.wake:
				continue
			case <-stop:
				return nil
			}
		}
		runID := q.items[0].state.run.ID()
		count := 0
		for count < len(q.items) && q.items[count].state.run.ID() == runID {
			count++
		}
		batch := append([]*queuedCell{}, q.items[:count]...)
		q.items = append([]*queuedCell{}, q.items[count:]...)
		q.mu.Unlock()
		return batch
	}
}

func (q *deviceQueue) removeRun(runID string) []*queuedCell {
	q.mu.Lock()
	defer q.mu.Unlock()
	removed := []*queuedCell{}
	kept := q.items[:0]
	for _, item := range q.items {
		if item.state.run.ID() == runID {
			removed = append(removed, item)
			continue
		}
		kept = append(kept, item)
	}
	q.items = kept
	return removed
}

func (o *Orchestrator) enqueueCells(batches map[string][]*queuedCell) {
	o.queueMu.Lock()
	defer o.queueMu.Unlock()
	for deviceID, items := range batches {
		if len(items) == 0 {
			continue
		}
		queue := o.deviceQueues[deviceID]
		if queue == nil {
			queue = &deviceQueue{wake: make(chan struct{}, 1)}
			o.deviceQueues[deviceID] = queue
			o.queueWG.Add(1)
			go o.runDeviceQueue(deviceID, queue)
		}
		queue.push(items)
	}
}

func (o *Orchestrator) removeQueuedRun(runID string) []*queuedCell {
	o.queueMu.Lock()
	defer o.queueMu.Unlock()
	removed := []*queuedCell{}
	for _, queue := range o.deviceQueues {
		removed = append(removed, queue.removeRun(runID)...)
	}
	return removed
}

func (o *Orchestrator) runDeviceQueue(deviceID string, queue *deviceQueue) {
	defer o.queueWG.Done()
	for {
		batch := queue.nextBatch(o.queueStop)
		if len(batch) == 0 {
			return
		}
		o.executeDeviceBatch(deviceID, batch)
	}
}

func (o *Orchestrator) executeDeviceBatch(deviceID string, batch []*queuedCell) {
	ctx := batch[0].state.ctx
	if err := ctx.Err(); err != nil {
		for _, item := range batch {
			if o.markQueuedCancelled(item) {
				item.state.cellDone()
			}
		}
		return
	}
	runnable := make([]*queuedCell, 0, len(batch))
	for _, item := range batch {
		switch {
		case !item.collected:
			cell := item.state.run.Cell(item.caseItem.CaseID, item.deviceID)
			cell.Begin()
			_ = cell.Finish(rundir.StatusFailed, "RUN_CASE_NOT_COLLECTED", 0)
			item.state.cellDone()
		case !item.applicable:
			cell := item.state.run.Cell(item.caseItem.CaseID, item.deviceID)
			cell.Begin()
			_ = cell.Finish(rundir.StatusSkipped, "PLATFORM_NOT_APPLICABLE", 0)
			item.state.cellDone()
		default:
			runnable = append(runnable, item)
		}
	}
	if len(runnable) == 0 {
		return
	}
	batch = runnable
	// A run never asks the user about preparation: the executor is installed
	// once per device by the operator on the devices page, and a batch whose
	// device carries no live session fails at this boundary instead.
	// Preparation failure is terminal for every cell of this batch on this
	// device; it is never retried inside the same run because all of this
	// run's cells for one device share this single batch.
	// Concurrent runs of the same device serialize here: the second one sees
	// the prepared session the first one established instead of preparing
	// again or failing on a transient DEVICE_BUSY.
	prepErr := o.ensureRunDevicePrepared(ctx, deviceID)
	if prepErr != nil {
		code := errs.CodeOf(prepErr)
		if code == "" {
			code = "DEVICE_PREPARE_FAILED"
		}
		for _, item := range batch {
			if ctx.Err() != nil {
				if o.markQueuedCancelled(item) {
					item.state.cellDone()
				}
				continue
			}
			if o.markQueuedFailed(item, code) {
				item.state.cellDone()
			}
		}
		return
	}
	release, err := o.acquireQueuedDevice(ctx, deviceID, batch[0].state.run.ID())
	if err != nil {
		for _, item := range batch {
			if ctx.Err() != nil || errors.Is(err, ErrStopping) {
				if o.markQueuedCancelled(item) {
					item.state.cellDone()
				}
				continue
			}
			if o.markQueuedFailed(item, err.Error()) {
				item.state.cellDone()
			}
		}
		return
	}
	o.Authority.DescribeDeviceRun(deviceID, batch[0].state.run.ID(), "", "")
	defer release()
	// Evidence belongs to the run that produced it. Clear it while the write
	// hold still fences other runs, so the next run never sees this frame as
	// its own execution evidence.
	defer o.clearRunObservation(deviceID)
	defer o.appCommits.Delete(deviceID)
	commit := batch[0].state.run.Plan().App.Commit
	if commit == "" {
		commit = "master"
	}
	o.appCommits.Store(deviceID, commit)
	if err = batch[0].state.run.Begin(); err != nil {
		for _, item := range batch {
			if o.markQueuedFailed(item, err.Error()) {
				item.state.cellDone()
			}
		}
		return
	}
	defer o.finishDeviceBatch(context.WithoutCancel(ctx), deviceID, batch[0].state.workspace, batch[0].state.run.ID(), batch)
	for _, item := range batch {
		o.executeQueuedCell(ctx, item)
		item.state.cellDone()
	}
}

// finishDeviceBatch returns the device to the user once every queued cell for
// this run has finished. The surrounding lease is still held here.
func (o *Orchestrator) finishDeviceBatch(ctx context.Context, deviceID, workspace, runID string, batch []*queuedCell) {
	device, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		slog.Error("read device for batch cleanup", "deviceId", deviceID, "error", err)
	} else {
		appID := frozenApp(batch[0].definition, device.Platform, device.Kind)
		manager, ok := o.Providers[device.Platform].(providers.AppManager)
		if appID == "" {
			slog.Warn("skip batch app terminate", "deviceId", deviceID, "reason", "APP_ID_NOT_DECLARED")
		} else if !ok {
			slog.Warn("skip batch app terminate", "deviceId", deviceID, "appId", appID, "reason", "APP_MANAGEMENT_UNSUPPORTED")
		} else if err := manager.ExecuteApp(ctx, device, providers.AppRequest{Action: "terminate", AppID: appID}, batchCommands{}); err != nil {
			slog.Warn("terminate batch app", "deviceId", deviceID, "appId", appID, "error", err)
		}
	}
	if o.Net != nil {
		if err := o.Net.StopRunDevice(ctx, deviceID, workspace, runID); err != nil {
			slog.Error("release device proxy", "deviceId", deviceID, "error", err)
		}
	}
}

type batchCommands struct{}

func (batchCommands) Run(ctx context.Context, command providers.Command) ([]byte, error) {
	return providers.Run(ctx, command)
}

func (batchCommands) RunFile(ctx context.Context, command providers.Command, path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	command.Stdin = data
	return providers.Run(ctx, command)
}

// ensureRunDevicePrepared verifies that this device carries a live prepared
// session and, on Harmony, that its transport forward is still the bound one.
// Preparation binds to the device, not to one workspace:
// the executor installed on the device serves every workspace, while each
// run's own workspace scope is enforced per operation. Preparation is never
// a run's side effect: installing executors and changing device settings is
// the operator's explicit act on the device page, and a run that would need
// it fails at the batch boundary instead. Runs of the same device serialize
// on the per-device mutex, which remains the fence between a device-page
// preparation (held by the studio owner) and this verification — without it
// a run could read the prepared map mid-install.
func (o *Orchestrator) ensureRunDevicePrepared(ctx context.Context, deviceID string) error {
	// The authority's lock is the same one PrepareDevice holds across the
	// whole install: the check either runs before a preparation begins or
	// after its session is complete, never against a half-written one.
	lock := o.Authority.PrepareLock(deviceID)
	lock.Lock()
	defer lock.Unlock()
	live, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	if live.SessionID == "" {
		return errors.New("DEVICE_NOT_PREPARED: prepare this device on the devices page first")
	}
	provider := o.Providers[live.Platform]
	if live.Platform == "harmony" {
		platform, ok := provider.(interface {
			VerifyHarmonyForward(context.Context, contracts.Device, int) error
			ProbeControl(context.Context, contracts.Device) error
		})
		if !ok {
			return errors.New("DEVICE_TRANSPORT_FORWARD_UNCHECKABLE")
		}
		if err := platform.VerifyHarmonyForward(ctx, live, providers.HarmonyNativeDevicePort); err != nil {
			return err
		}
		if err := platform.ProbeControl(ctx, live); err != nil {
			return err
		}
	}
	return nil
}

func (o *Orchestrator) acquireQueuedDevice(ctx context.Context, deviceID, runID string) (func(), error) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		release, err := o.Authority.AcquireDevice(deviceID, runID)
		if err == nil {
			return release, nil
		}
		if !errors.Is(err, occupy.ErrBusy) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-o.queueStop:
			return nil, errors.New("ENGINE_STOPPING")
		case <-ticker.C:
		}
	}
}

// executeQueuedCell runs every scheduled attempt for one cell. Every exit path
// leaves exactly one result row, so the batch settles the cell afterwards.
func (o *Orchestrator) executeQueuedCell(ctx context.Context, item *queuedCell) {
	run := item.state.run
	cell := run.Cell(item.caseItem.CaseID, item.deviceID)
	if ctx.Err() != nil {
		o.markQueuedCancelled(item)
		return
	}
	for attempt := 0; attempt < run.Plan().Repeat; attempt++ {
		if ctx.Err() != nil {
			return
		}
		current, err := o.Authority.LiveDevice(ctx, item.deviceID)
		if err != nil {
			if ctx.Err() != nil {
				o.markQueuedCancelled(item)
			} else {
				cell.Begin()
				_ = cell.Finish(rundir.StatusFailed, operationFailure(err), 0)
			}
			return
		}
		_ = o.ExecuteCell(ctx, CellJob{
			Run: run, Cell: cell, Definition: item.definition, Test: item.test,
			CasePath: item.caseItem.Path, WorkspaceID: item.state.workspace, Device: current, Provider: item.provider,
		})
	}
}

func (o *Orchestrator) cancelFileState(state *fileRun) {
	state.cancelled.Store(true)
	state.cancel(context.Canceled)
	for _, item := range o.removeQueuedRun(state.run.ID()) {
		if o.markQueuedCancelled(item) {
			item.state.cellDone()
		}
	}
}

func (o *Orchestrator) markQueuedCancelled(item *queuedCell) bool {
	cell := item.state.run.Cell(item.caseItem.CaseID, item.deviceID)
	if lastCellResult(item.state.run, item.caseItem.CaseID, item.deviceID).Status == "" {
		cell.Begin()
		_ = cell.Finish(rundir.StatusCancelled, "CANCELLED", 0)
		return true
	}
	return false
}

func (o *Orchestrator) markQueuedFailed(item *queuedCell, reason string) bool {
	cell := item.state.run.Cell(item.caseItem.CaseID, item.deviceID)
	if lastCellResult(item.state.run, item.caseItem.CaseID, item.deviceID).Status == "" {
		cell.Begin()
		_ = cell.Finish(rundir.StatusFailed, reason, 0)
		return true
	}
	return false
}

func (o *Orchestrator) closeDeviceQueues() {
	o.queueOnce.Do(func() {
		close(o.queueStop)
	})
	o.queueWG.Wait()
}
