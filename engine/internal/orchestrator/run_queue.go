package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/errs"
	"github.com/vilox-io/vilox/engine/internal/occupy"
	"github.com/vilox-io/vilox/engine/internal/providers"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// fileRun coordinates one run across all device queues. A batch settles its
// cells together after returning the device and releasing its capture.
type fileRun struct {
	o          *Orchestrator
	run        *rundir.Run
	ctx        context.Context
	cancel     context.CancelCauseFunc
	workspace  string
	definition workersup.Definition
}

func (o *Orchestrator) registerFileRun(workspace string, run *rundir.Run, definition workersup.Definition) *fileRun {
	ctx, cancel := context.WithCancelCause(context.Background())
	state := &fileRun{o: o, run: run, ctx: ctx, cancel: cancel, workspace: workspace, definition: definition}
	o.fileRuns.Store(run.ID(), state)
	return state
}

func (r *fileRun) moveBatch(from, to string, count int) error {
	done, err := r.run.MoveBatch(from, to, count, func(record rundir.Record) {
		r.o.publishRunRecord(r.workspace, record)
	})
	if err != nil {
		slog.Error("update run phase", "runId", r.run.ID(), "error", err)
		return err
	}
	if done {
		r.o.Workers.ReleaseDefinition(r.definition)
		return r.finish("")
	}
	return nil
}

func (r *fileRun) finish(status string) error {
	if r.ctx.Err() != nil {
		status = rundir.StatusCancelled
	}
	err := r.run.Finish(status)
	r.o.fileRuns.Delete(r.run.ID())
	r.cancel(nil)
	if err != nil {
		slog.Error("finish run", "runId", r.run.ID(), "error", err)
		return err
	}
	r.o.publishRunRecord(r.workspace, r.run.Record())
	return nil
}

type queuedCell struct {
	state         *fileRun
	caseItem      rundir.Case
	test          workersup.ManifestTest
	definition    workersup.Definition
	provider      providers.Provider
	deviceID      string
	collected     bool
	applicable    bool
	ensureCapture func(context.Context) (string, error)
}

// batchCapture owns the capture lifecycle of one device batch. Its zero value
// is open: batches may lazily create capture through ensure until close runs.
// One mutex serializes the whole acquisition — the iOS simulator gate acquire
// plus EnsureRunDevice — against the whole teardown — StopRunDevice plus the
// gate release. Once close has run, a late capture operation fails instead of
// recreating a session nobody would release.
type batchCapture struct {
	orchestrator *Orchestrator
	deviceID     string
	workspace    string
	runID        string

	mu       sync.Mutex
	proxy    string
	macGate  func()
	closed   bool
	closeErr error
}

func newBatchCapture(o *Orchestrator, deviceID, workspace, runID string) *batchCapture {
	return &batchCapture{orchestrator: o, deviceID: deviceID, workspace: workspace, runID: runID}
}

// ensure establishes this batch's capture once and returns its proxy address.
// The critical section covers the full acquisition: a close cannot start
// StopRunDevice while EnsureRunDevice is still registering the session, and
// an ensure that enters after close sees closed and never recreates capture.
func (c *batchCapture) ensure(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return "", errors.New("RUN_BATCH_CAPTURE_CLOSED")
	}
	if c.proxy != "" {
		return c.proxy, nil
	}
	o := c.orchestrator
	if o == nil || o.Net == nil {
		return "", errors.New("CAPTURE_UNAVAILABLE")
	}
	device, err := o.Authority.LiveDevice(ctx, c.deviceID)
	if err != nil {
		return "", err
	}
	var release func()
	if macSystemCaptureDevice(device) {
		release, err = o.iosSimulatorGate.acquire(ctx)
		if err != nil {
			return "", err
		}
	}
	proxy, err := o.Net.EnsureRunDevice(ctx, device, c.workspace, c.runID)
	if err != nil {
		if release != nil {
			release()
		}
		return "", err
	}
	c.proxy = proxy
	c.macGate = release
	return proxy, nil
}

// close tears the batch capture down inside the same critical section:
// StopRunDevice completes before the iOS simulator gate is released, so the
// next simulator batch cannot inherit draining connections on the shared Mac
// proxy endpoint. The gate handoff only wakes the next waiter; that waiter
// still serializes its own acquisition through its own batch capture.
func (c *batchCapture) close(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return c.closeErr
	}
	c.closed = true
	release := c.macGate
	c.macGate = nil
	var result error
	if c.orchestrator != nil && c.orchestrator.Net != nil {
		result = c.orchestrator.Net.StopRunDevice(ctx, c.deviceID, c.workspace, c.runID)
	}
	c.closeErr = result
	if release != nil {
		release()
	}
	return result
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
	state := batch[0].state
	count := len(batch)
	phase := rundir.StatusQueued
	advance := func(next string) error {
		previous := phase
		phase = next
		return state.moveBatch(previous, next, count)
	}
	defer advance("")
	ctx := state.ctx
	if err := ctx.Err(); err != nil {
		for _, item := range batch {
			o.markQueuedCancelled(item)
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
			o.publishQueuedCellUpdated(item)
		case !item.applicable:
			cell := item.state.run.Cell(item.caseItem.CaseID, item.deviceID)
			cell.Begin()
			_ = cell.Finish(rundir.StatusSkipped, "PLATFORM_NOT_APPLICABLE", 0)
			o.publishQueuedCellUpdated(item)
		default:
			runnable = append(runnable, item)
		}
	}
	if len(runnable) == 0 {
		return
	}
	batch = runnable
	if err := advance(rundir.PhasePreparing); err != nil {
		o.failUnpreparedBatch(ctx, batch, err.Error())
		return
	}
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
		slog.Error("batch device prepare failed", "deviceId", deviceID, "code", code, "error", prepErr)
		o.failUnpreparedBatch(ctx, batch, code)
		return
	}
	release, err := o.acquireQueuedDevice(ctx, deviceID, batch[0].state.run.ID())
	if err != nil {
		for _, item := range batch {
			if ctx.Err() != nil || errors.Is(err, ErrStopping) {
				o.markQueuedCancelled(item)
				continue
			}
			o.markQueuedFailed(item, err.Error())
		}
		return
	}
	o.Authority.DescribeDeviceRun(deviceID, batch[0].state.run.ID(), "", "")
	defer release()
	var capture *batchCapture
	// Capture owns device proxy state, so it must close while the batch still
	// owns the device lease. Registering this defer after defer release() makes
	// LIFO cleanup run StopRunDevice first and release the device only after
	// the endpoint is closed.
	defer func() {
		if capture == nil {
			return
		}
		cleanupCtx := context.WithoutCancel(ctx)
		if closeErr := capture.close(cleanupCtx); closeErr != nil {
			code := errs.CodeOf(closeErr)
			if code == "" {
				code = "CAPTURE_CLEANUP_FAILED"
			}
			slog.Error("release device proxy", "runId", state.run.ID(), "deviceId", deviceID, "code", code, "error", closeErr)
			if recordErr := state.run.RecordCaptureCleanupError(deviceID, code); recordErr != nil {
				slog.Error("record capture cleanup error", "runId", state.run.ID(), "deviceId", deviceID, "error", recordErr)
			}
		}
	}()
	started := false
	defer func() {
		_ = advance(rundir.PhaseFinishing)
		if started {
			defer o.clearRunObservation(deviceID)
			defer o.appCommits.Delete(deviceID)
			o.finishDeviceBatch(context.WithoutCancel(ctx), deviceID, batch)
		}
	}()
	if batch[0].provider.Platform() == "android" {
		probeErr := o.probeAndroidRunDevice(ctx, batch[0].provider, deviceID)
		if probeErr != nil {
			code := errs.CodeOf(probeErr)
			if code == "" {
				code = "DEVICE_PREPARE_FAILED"
			}
			slog.Error("batch android control probe failed", "deviceId", deviceID, "code", code, "error", probeErr)
			o.failUnpreparedBatch(ctx, batch, code)
			return
		}
	}
	capture = newBatchCapture(o, deviceID, state.workspace, state.run.ID())
	for _, item := range batch {
		item.ensureCapture = capture.ensure
	}
	// The batch owns the device under the run's lease, so this is the only
	// point where the installed copy of the tested App can be aligned with the
	// exact artifact the run resolved without racing another run. Doing it
	// here — once per device batch, before capture and before the first cell —
	// keeps staleness out of every cell: an operator who rebuilt the App on
	// the host does not silently execute the previous build that the device
	// still carries, and a cell without an explicit reset declaration is not
	// a licence to drift. Skipping when the fingerprints already agree is the
	// steady-state fast path; mismatch or absence installs exactly this
	// artifact over whatever the device carries, including a newer build.
	if freshErr := o.ensureRunDeviceAppFresh(ctx, deviceID, batch[0]); freshErr != nil {
		code := errs.CodeOf(freshErr)
		if code == "" {
			code = "APP_FRESHNESS_CHECK_FAILED"
		}
		slog.Error("batch app freshness failed", "deviceId", deviceID, "code", code, "error", freshErr)
		for _, item := range batch {
			if ctx.Err() != nil {
				o.markQueuedCancelled(item)
				continue
			}
			o.markQueuedFailed(item, code)
		}
		return
	}
	// Capture is batch-scoped, never cell-scoped: the device proxy, reverse
	// forward and Mac system proxy are established through this batch's capture
	// object and torn down by its close after the last cell. Cells only attach
	// their attempts to this session. A capture conflict is terminal for the
	// whole batch instead of 348ms into every single cell.
	if o.Net != nil {
		// Capture is on-demand, never unconditional: a batch whose every cell
		// uses only the UI must not take over the device proxy or the Mac
		// system proxy. Switching the Mac proxy for a batch that never decrypts
		// TLS is what routed the operator's own browser traffic through Vilox
		// and broke their networking. The workspace state is still refreshed so
		// attempts can register their flow cursor; refreshing compiles only the
		// configuration cache and does not open the proxy.
		needCapture, captureErr := batchCaptureInUse(ctx, o.Net, deviceID, batch)
		if captureErr != nil {
			o.failUnpreparedBatch(ctx, batch, operationFailure(captureErr))
			return
		}
		if !needCapture {
			if err := o.Net.RefreshWorkspace(ctx, batch[0].state.workspace); err != nil {
				o.failUnpreparedBatch(ctx, batch, operationFailure(err))
				return
			}
		}
		// iOS simulators share the Mac system proxy. capture.ensure owns that
		// gate for the whole lifecycle and capture.close releases it only after
		// StopRunDevice has closed this batch's endpoint and drained its open
		// connections. Other platforms never wait on the shared Mac proxy gate.
		if needCapture {
			if _, gateErr := capture.ensure(ctx); gateErr != nil {
				if ctx.Err() == nil {
					slog.Warn("start device capture", "runId", batch[0].state.run.ID(), "deviceId", deviceID, "error", gateErr)
				}
				for _, item := range batch {
					if ctx.Err() != nil {
						o.markQueuedCancelled(item)
						continue
					}
					o.markQueuedFailed(item, "CAPTURE_UNAVAILABLE")
				}
				return
			}
		}
	}
	if ctx.Err() != nil {
		for _, item := range batch {
			o.markQueuedCancelled(item)
		}
		return
	}
	if err = advance(rundir.PhaseRunning); err != nil {
		o.failUnpreparedBatch(ctx, batch, err.Error())
		return
	}
	started = true
	commit := state.run.Plan().App.Commit
	if commit == "" {
		commit = "master"
	}
	o.appCommits.Store(deviceID, commit)
	for _, item := range batch {
		o.executeQueuedCell(ctx, item)
	}
}

func macSystemCaptureDevice(device contracts.Device) bool {
	return device.Platform == "ios" && device.Kind == "simulator"
}

// finishDeviceBatch returns the device to the user once every queued cell for
// this run has finished. The surrounding lease is still held here.
func (o *Orchestrator) finishDeviceBatch(ctx context.Context, deviceID string, batch []*queuedCell) {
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
// session, that Harmony's transport forward is still the bound one, and that
// an iOS simulator's prepared Runner still answers its control endpoint.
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
	if live.Platform == "ios" && live.Kind == "simulator" {
		platform, ok := provider.(interface {
			ProbeControl(context.Context, contracts.Device) error
		})
		if !ok {
			return errors.New("DEVICE_CONTROL_PROBE_UNAVAILABLE")
		}
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		probeErr := platform.ProbeControl(probeCtx, live)
		cancel()
		if probeErr != nil {
			if providers.RunnerDeathTransport(probeErr) {
				return fmt.Errorf("DEVICE_NOT_PREPARED: prepare this device explicitly on the devices page before starting the run: %w", probeErr)
			}
			return probeErr
		}
	}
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

// probeAndroidRunDevice qualifies the Android SDK channel only after the run
// owns the Execute lease. verifySDK consumes the runner's single native UI
// slot, so probing before the lease can race a Studio observation read and
// condemn an otherwise healthy batch.
func (o *Orchestrator) probeAndroidRunDevice(ctx context.Context, provider providers.Provider, deviceID string) error {
	platform, ok := provider.(interface {
		ProbeControl(context.Context, contracts.Device) error
	})
	if !ok {
		return errors.New("DEVICE_CONTROL_PROBE_UNAVAILABLE")
	}
	live, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	if live.SessionID == "" {
		return errors.New("DEVICE_NOT_PREPARED: prepare this device on the devices page first")
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	probeErr := platform.ProbeControl(probeCtx, live)
	cancel()
	if probeErr == nil {
		return nil
	}
	var protocol *providers.ProtocolError
	if errors.As(probeErr, &protocol) && protocol.Code == "NATIVE_SDK_CHANNEL_UNAVAILABLE" {
		return fmt.Errorf("DEVICE_NOT_PREPARED: prepare this device explicitly on the devices page before starting the run: %w", probeErr)
	}
	if providers.RunnerDeathTransport(probeErr) {
		return fmt.Errorf("DEVICE_NOT_PREPARED: prepare this device explicitly on the devices page before starting the run: %w", probeErr)
	}
	return probeErr
}

func (o *Orchestrator) failUnpreparedBatch(ctx context.Context, batch []*queuedCell, code string) {
	for _, item := range batch {
		if ctx.Err() != nil {
			o.markQueuedCancelled(item)
			continue
		}
		o.markQueuedFailed(item, code)
	}
}

// ensureRunDeviceAppFresh aligns the installed copy of the tested App with
// the exact artifact this run resolved. It is the owning layer for the
// "device executes the build the workspace just produced" invariant: neither
// the explicit vilox app install path nor the reinstall reset can carry it,
// because both require an author or operator to notice staleness first.
//
// The owning scope is one device batch, not one cell: cells of the same run
// on the same device share the artifact, so a per-cell check would either
// repeat the transfer or depend on ordering between cells. The check runs
// under the run's device lease, after preparation verification, so it cannot
// race a device-page preparation or another run.
//
// Runs whose plan carries no artifact or whose definition declares no App for
// the device's platform+kind skip the check without failing: the same inputs
// already gate every downstream install decision, so freshness cannot invent
// an artifact the run never named. Providers that do not implement the
// freshness contract treat the device as observability-limited and fail
// closed instead of silently drifting.
func (o *Orchestrator) ensureRunDeviceAppFresh(ctx context.Context, deviceID string, item *queuedCell) error {
	device, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	appID := frozenApp(item.definition, device.Platform, device.Kind)
	if appID == "" {
		return nil
	}
	workspace, err := o.Workspace(ctx, item.state.workspace)
	if err != nil {
		return err
	}
	artifact := resetArtifact(item.definition, device, workspace.Root, item.state.run.Plan().App.Path)
	if artifact == "" {
		// A run whose plan carries no artifact and whose definition declares no
		// install target cannot be freshened: the Engine has nothing to compare
		// the installed copy against. This is the same skip the reinstall reset
		// already makes when its artifact input is missing, so it stays a skip
		// here — but it is recorded, because a stale-device false failure is
		// undiagnosable without it.
		slog.Warn("skip batch app freshness check", "deviceId", deviceID, "appId", appID, "reason", "APP_ARTIFACT_NOT_DECLARED")
		return nil
	}
	platform, ok := o.Providers[device.Platform]
	if !ok {
		return errors.New("APP_FRESHNESS_PROVIDER_MISSING")
	}
	freshness, ok := platform.(providers.AppFreshness)
	if !ok {
		return fmt.Errorf("APP_FRESHNESS_UNSUPPORTED platform %s does not implement the freshness contract", device.Platform)
	}
	// The batch context carries no deadline because the batch itself is bounded
	// by its cells, not by a single operation budget. iOS physical install
	// requires the admitted operation to own an immutable deadline so devicectl
	// is never asked to outlive it; five minutes matches the platform install
	// timeouts the providers already use elsewhere.
	freshCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := freshness.EnsureAppFresh(freshCtx, device, appID, artifact, batchCommands{}); err != nil {
		return err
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
	for attempt := 0; attempt < run.Plan().Repeat; attempt++ {
		if ctx.Err() != nil {
			o.markQueuedCancelled(item)
			return
		}
		// A case that started against the now-dead runner has already failed
		// honestly. Between cells the run can rebuild instead: probing the
		// control channel before each attempt keeps one dead runner from
		// failing every remaining cell of the batch. Only iOS physical
		// runners are proven to die this way; other platforms keep their
		// existing verification. The rebuild runs under this batch's own
		// write lease, so ReprepareHeld — not a fresh acquisition — is the
		// only correct preparation entry.
		current, err := o.recoverRunDevice(ctx, item.deviceID)
		if err == nil {
			err = o.ExecuteCell(ctx, CellJob{
				Run: run, Cell: cell, Definition: item.definition, Test: item.test,
				CasePath: item.caseItem.Path, WorkspaceID: item.state.workspace, Device: current, Provider: item.provider,
				EnsureCapture: item.ensureCapture,
			})
		}
		if err != nil {
			if ctx.Err() != nil {
				o.markQueuedCancelled(item)
			} else {
				cell.Begin()
				_ = cell.Finish(rundir.StatusFailed, operationFailure(err), 0)
				o.publishQueuedCellUpdated(item)
			}
			return
		}
	}
}

// recoverRunDevice probes the prepared runner's control channel before an
// attempt starts and rebuilds it once if the transport proves the runner
// dead. The probe is the session-less hello: it answers whether the runner
// process is alive without depending on the very session identity a rebuild
// will replace. Anything other than a transport fingerprint — a protocol
// refusal, a live runner in a stopped state — is the runner answering, and
// the attempt proceeds against it exactly as before; rebuilding there would
// hide a real defect.
func (o *Orchestrator) recoverRunDevice(ctx context.Context, deviceID string) (contracts.Device, error) {
	lock := o.Authority.PrepareLock(deviceID)
	lock.Lock()
	live, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		lock.Unlock()
		return contracts.Device{}, err
	}
	if live.Platform != "ios" || live.Kind != "physical" || live.SessionID == "" {
		lock.Unlock()
		return live, nil
	}
	provider, ok := o.Providers[live.Platform].(interface {
		ProbeControl(context.Context, contracts.Device) error
	})
	if !ok {
		lock.Unlock()
		return live, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	probeErr := provider.ProbeControl(probeCtx, live)
	cancel()
	lock.Unlock()
	if probeErr == nil || !providers.RunnerDeathTransport(probeErr) {
		return live, nil
	}
	slog.WarnContext(ctx, "runner_death_detected", "deviceId", deviceID, "preparationId", live.PreparationID, "stage", "run_boundary", "causes", operationFailure(probeErr))
	slog.InfoContext(ctx, "reprepare_started", "deviceId", deviceID, "stage", "run_boundary")
	device, err := o.Authority.ReprepareHeld(ctx, live)
	if err != nil {
		slog.WarnContext(ctx, "reprepare_failed", "deviceId", deviceID, "stage", "run_boundary", "causes", operationFailure(err))
		return contracts.Device{}, err
	}
	slog.InfoContext(ctx, "reprepare_succeeded", "deviceId", deviceID, "preparationId", device.PreparationID, "stage", "run_boundary")
	return device, nil
}

func (o *Orchestrator) cancelQueuedCells(state *fileRun) {
	removed := o.removeQueuedRun(state.run.ID())
	for _, item := range removed {
		o.markQueuedCancelled(item)
	}
	if len(removed) != 0 {
		_ = state.moveBatch(rundir.StatusQueued, "", len(removed))
	}
}

func (o *Orchestrator) markQueuedCancelled(item *queuedCell) {
	o.finishQueuedCell(item, rundir.StatusCancelled, "CANCELLED")
}

func (o *Orchestrator) markQueuedFailed(item *queuedCell, reason string) {
	o.finishQueuedCell(item, rundir.StatusFailed, reason)
}

func (o *Orchestrator) finishQueuedCell(item *queuedCell, status, reason string) {
	cell := item.state.run.Cell(item.caseItem.CaseID, item.deviceID)
	if lastCellResult(item.state.run, item.caseItem.CaseID, item.deviceID).Status == "" {
		cell.Begin()
		_ = cell.Finish(status, reason, 0)
		o.publishQueuedCellUpdated(item)
	}
}

func (o *Orchestrator) publishQueuedCellUpdated(item *queuedCell) {
	o.publishRunRecord(item.state.workspace, item.state.run.Record(),
		rundir.CellRef{CaseID: item.caseItem.CaseID, DeviceID: item.deviceID})
}

func (o *Orchestrator) closeDeviceQueues() {
	o.queueOnce.Do(func() {
		close(o.queueStop)
	})
	o.queueWG.Wait()
}
