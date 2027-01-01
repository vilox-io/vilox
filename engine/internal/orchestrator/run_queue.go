package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/hoststorage"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/occupy"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// fileRun coordinates one run across all device queues. A batch settles its
// cells together after returning the device and releasing its capture.
type fileRun struct {
	pause  atomic.Bool
	parked map[string][]*queuedCell // protected by o.runMu

	captions          model.CaptionCache
	referenceDeviceID string
	o                 *Orchestrator
	run               *rundir.Run
	ctx               context.Context
	cancel            context.CancelCauseFunc
	workspace         string
	definition        workersup.Definition
}

func (o *Orchestrator) registerFileRun(workspace string, run *rundir.Run, definition workersup.Definition) *fileRun {
	ctx, cancel := context.WithCancelCause(context.Background())
	state := &fileRun{o: o, run: run, ctx: ctx, cancel: cancel, workspace: workspace, definition: definition}
	run.OnStorageFailure(cancel)
	context.AfterFunc(ctx, func() {
		if hoststorage.Failure(context.Cause(ctx)) != nil {
			o.cancelQueuedCells(state)
		}
	})
	o.fileRuns.Store(run.ID(), state)
	return state
}

func (o *Orchestrator) fileRunState(runID string) *fileRun {
	if value, ok := o.fileRuns.Load(runID); ok {
		return value.(*fileRun)
	}
	return nil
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
	if cause := context.Cause(r.ctx); hoststorage.Failure(cause) != nil {
		r.run.MarkArchiveFailure(errs.CodeOf(cause))
		slog.Error("host storage exhausted", "runId", r.run.ID(), "error", cause)
	}
	cleanupErr := os.RemoveAll(rundir.InputsWorkspaceRoot(r.run.Dir()))
	if cleanupErr != nil {
		slog.Warn("remove run input workspace", "runId", r.run.ID(), "error", cleanupErr)
	}
	err := r.run.Finish(status)
	r.o.fileRuns.Delete(r.run.ID())
	r.cancel(nil)
	if err != nil {
		if cause := hoststorage.Failure(err); cause != nil {
			err = cause
		}
		slog.Error("finish run", "runId", r.run.ID(), "error", err)
		return err
	}
	r.o.publishRunRecord(r.workspace, r.run.Record())
	return cleanupErr
}

type queuedCell struct {
	capabilityProblem string
	capture           cellCapture
	state             *fileRun
	caseItem          rundir.Case
	test              workersup.ManifestTest
	provider          providers.Provider
	deviceID          string
	target            cellTarget
	targetErr         error
	collected         bool
	applicable        bool
	ensureCapture     func(context.Context) (string, error)
	batchLogs         BatchLogSession
	batchReplay       BatchReplaySession
	replayUnavailable bool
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

	mu        sync.Mutex
	proxy     string
	attempted bool
	macGate   func()
	closed    bool
	closeErr  error
}

func newBatchCapture(o *Orchestrator, deviceID, workspace, runID string) *batchCapture {
	return &batchCapture{orchestrator: o, deviceID: deviceID, workspace: workspace, runID: runID}
}

func (c *batchCapture) ensureRunDeviceTimed(ctx context.Context, device contracts.Device) (string, error) {
	o := c.orchestrator
	deviceStarted := time.Now()
	proxy, err := o.Net.EnsureRunDevice(ctx, device, c.workspace, c.runID)
	deviceDuration := time.Since(deviceStarted).Milliseconds()
	if state := o.fileRunState(c.runID); state != nil {
		state.run.RecordTiming(c.deviceID, rundir.TimingProxy, deviceDuration)
	}
	return proxy, err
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
	if err := ctx.Err(); err != nil {
		return "", err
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
	if macSystemCaptureDevice(device) && c.macGate == nil {
		release, err := o.iosSimulatorGate.acquire(ctx)
		if err != nil {
			return "", err
		}
		c.macGate = release
	}
	// Setup can change a proxy even when it fails. Roll back this acquisition
	// before the next cell can request its own capture.
	c.attempted = true
	proxy, err := c.ensureRunDeviceTimed(ctx, device)
	if err != nil {
		c.releaseLocked(ctx)
		return "", err
	}
	c.proxy = proxy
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
	if !c.closed {
		c.closed = true
		c.releaseLocked(ctx)
	}
	return c.closeErr
}

func (c *batchCapture) releaseLocked(ctx context.Context) {
	release := c.macGate
	c.macGate = nil
	if c.attempted {
		c.attempted = false
		c.proxy = ""
		started := time.Now()
		c.closeErr = c.orchestrator.Net.StopRunDevice(ctx, c.deviceID, c.workspace, c.runID)
		if c.closeErr != nil {
			// Ownership is unresolved. Preserve this error for batch cleanup.
			c.closed = true
		}
		if state := c.orchestrator.fileRunState(c.runID); state != nil {
			state.run.RecordTiming(c.deviceID, rundir.TimingCleanup, time.Since(started).Milliseconds())
		}
	}
	if release != nil {
		release()
	}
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
	clear(q.items[len(kept):])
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
		state.run.AdvanceDeviceBatch(deviceID, next)
		return state.moveBatch(previous, next, count)
	}
	// Registered first so the batch clock includes app and proxy cleanup.
	var pending []*queuedCell
	defer func() {
		// Defer parking until logs, proxy and lease have closed. The remaining
		// count still belongs to this phase while those resources are live.
		state.run.AdvanceDeviceBatch(deviceID, "")
		if len(pending) > 0 {
			o.parkCells(state, deviceID, phase, pending)
			count -= len(pending)
		}
		if count > 0 {
			_ = state.moveBatch(phase, "", count)
		}
	}()
	ctx := state.ctx
	if err := ctx.Err(); err != nil {
		o.finishStoppedBatch(batch)
		return
	}
	if state.pause.Load() {
		pending = batch
		return
	}
	liveDevice, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		o.failBatchBlocked(ctx, batch, blockedReason(err, "DEVICE_UNAVAILABLE"))
		return
	}
	if ctx.Err() != nil {
		o.finishStoppedBatch(batch)
		return
	}
	var decisions []rundir.QueueDecision
	if planned, known := snapshotDevice(state.run.Plan(), deviceID); known && (planned.Platform != liveDevice.Platform || planned.Kind != liveDevice.Kind) {
		o.failBatchBlocked(ctx, batch, "DEVICE_TARGET_CHANGED")
		return
	}
	runnable := make([]*queuedCell, 0, len(batch))
	for _, item := range batch {
		switch {
		case !item.collected:
			decisions = append(decisions, item.decision(rundir.StatusBlocked, "RUN_CASE_NOT_COLLECTED"))
		case !item.applicable:
			decisions = append(decisions, item.decision(rundir.StatusSkipped, "PLATFORM_NOT_APPLICABLE"))
		case item.capabilityProblem != "":
			decisions = append(decisions, item.decision(rundir.StatusBlocked, item.capabilityProblem))
		case item.targetErr != nil:
			decisions = append(decisions, item.decision(rundir.StatusBlocked, item.targetErr.Error()))
		case item.capture.err != nil:
			decisions = append(decisions, item.decision(rundir.StatusBlocked, blockedReason(item.capture.err, "NETWORK_CAPTURE_INVALID")))
		default:
			runnable = append(runnable, item)
		}
	}
	state.finishDecisions(decisions)
	if len(runnable) == 0 {
		return
	}
	batch = runnable
	if err := advance(rundir.PhasePreparing); err != nil {
		o.failBatchBlocked(ctx, batch, blockedReason(err, "RUN_PHASE_MOVE_FAILED"))
		return
	}
	// Claim the device before probing its executor. A prepare from another
	// Engine can replace the session, including its control transport.
	release, err := o.acquireQueuedDevice(ctx, deviceID, state)
	if err != nil {
		if errors.Is(err, ErrStopping) {
			o.finishStoppedBatch(batch)
		} else {
			o.failBatchBlocked(ctx, batch, blockedReason(err, "DEVICE_ACQUIRE_FAILED"))
		}
		return
	}
	if release == nil {
		pending = batch
		return
	}
	defer release()
	o.Authority.DescribeDeviceRun(deviceID, state.run.ID(), "", "")
	prepareStarted := time.Now()
	prepErr := o.ensureRunDevicePrepared(ctx, deviceID)
	state.run.RecordTiming(deviceID, rundir.TimingPrepare, time.Since(prepareStarted).Milliseconds())
	if prepErr != nil {
		code := blockedReason(prepErr, "DEVICE_PREPARE_FAILED")
		if ctx.Err() == nil {
			slog.Error("batch device prepare failed", "runId", state.run.ID(), "deviceId", deviceID, "code", code, "error", prepErr)
		}
		o.failBatchBlocked(ctx, batch, code)
		return
	}
	// Close streams, terminate touched apps and restore capture before giving
	// up the device lease. A paused batch parks its cells after all four.
	capture := newBatchCapture(o, deviceID, state.workspace, state.run.ID())
	defer func() {
		if closeErr := capture.close(ctx); closeErr != nil {
			recordCleanupFailure(state.run, deviceID, "capture", closeErr)
		}
	}()
	started := false
	cleanupApps := make(map[string]providers.Provider)
	defer func() {
		_ = advance(rundir.PhaseFinishing)
		if started {
			defer o.clearRunObservation(deviceID)
			defer o.appCommits.Delete(deviceID)
			if len(cleanupApps) != 0 {
				state.terminateBatchApps(deviceID, cleanupApps)
			}
		}
	}()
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
	freshStarted := time.Now()
	freshChecked := false
	// A present, empty reason means this package was already checked.
	freshness := map[string]string{}
	decisions = decisions[:0]
	for _, item := range batch {
		if ctx.Err() != nil {
			break
		}
		appID := item.target.app.PackageID
		reason, seen := freshness[appID]
		if !seen {
			checked, freshErr := o.ensureRunDeviceAppFresh(ctx, deviceID, item)
			freshChecked = freshChecked || checked
			if freshErr != nil && ctx.Err() == nil {
				reason = blockedReason(freshErr, "APP_FRESHNESS_CHECK_FAILED")
				slog.Error("batch app freshness failed", "runId", state.run.ID(), "deviceId", deviceID, "appId", appID, "code", reason, "error", freshErr)
			}
			freshness[appID] = reason
		}
		if reason != "" {
			decisions = append(decisions, item.decision(rundir.StatusBlocked, reason))
		}
	}
	if freshChecked {
		state.run.RecordTiming(deviceID, rundir.TimingPrepare, time.Since(freshStarted).Milliseconds())
	}
	if ctx.Err() != nil {
		o.finishStoppedBatch(batch)
		return
	}
	if len(decisions) != 0 {
		state.finishDecisions(decisions)
		batch = slices.DeleteFunc(batch, func(item *queuedCell) bool {
			return freshness[item.target.app.PackageID] != ""
		})
		if len(batch) == 0 {
			return
		}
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
		// and broke their networking.
		// iOS simulators share the Mac system proxy. capture.ensure owns that
		// gate for the whole lifecycle and capture.close releases it only after
		// StopRunDevice has closed this batch's endpoint and drained its open
		// connections. Other platforms never wait on the shared Mac proxy gate.
		if batchCaptureInUse(o.Net, deviceID, batch) {
			if _, gateErr := capture.ensure(ctx); gateErr != nil {
				code := blockedReason(gateErr, "CAPTURE_UNAVAILABLE")
				if ctx.Err() == nil {
					slog.Warn("start device capture", "runId", state.run.ID(), "deviceId", deviceID, "code", code, "error", gateErr)
				}
				o.failBatchBlocked(ctx, batch, code)
				return
			}
		}
	}
	if ctx.Err() != nil {
		o.finishStoppedBatch(batch)
		return
	}
	if err = advance(rundir.PhaseRunning); err != nil {
		o.failBatchBlocked(ctx, batch, blockedReason(err, "RUN_PHASE_MOVE_FAILED"))
		return
	}
	started = true
	o.appCommits.Store(deviceID, state.run.Plan().App.Commit)
	// Saving a WLAN proxy can replace the wireless HDC connection. Bind the
	// stream to the resulting connection and release it before proxy restore.
	var logs BatchLogSession
	if o.StartBatchLogs != nil && ctx.Err() == nil {
		// Discovery can be cancelled during startup. Once attached the stream
		// belongs to the batch, including the last in-flight input's receipt.
		stream, stopLogs := context.WithCancel(context.WithoutCancel(ctx))
		stopStartup := context.AfterFunc(ctx, stopLogs)
		logs = o.StartBatchLogs(stream, deviceID, state.run.ReportWriteError)
		stopStartup()
		defer func() {
			stopLogs()
			state.run.MarkDeviceLogFailures(logs.Close())
		}()
	}
	var replay BatchReplaySession
	var replayErr error
	if cfg := state.run.Plan().FailureReplay; cfg != nil && cfg.Enabled && o.StartBatchReplay != nil && ctx.Err() == nil {
		replay, replayErr = o.StartBatchReplay(ctx, deviceID, int(cfg.WindowSeconds))
		if replayErr != nil {
			slog.Warn("start failure replay buffer", "runId", state.run.ID(), "deviceId", deviceID, "error", replayErr)
		}
		if replay != nil {
			defer replay.Close()
		}
	}
	// The batch loop is the cell-dispatch boundary: once the run is cancelled
	// no further cell may start executing, and every undispatched cell settles
	// before teardown. A host storage failure blocks pending work.
	for index, item := range batch {
		if ctx.Err() != nil {
			o.finishStoppedBatch(batch[index:])
			return
		}
		if state.pause.Load() {
			pending = batch[index:]
			return
		}
		item.batchLogs = logs
		item.batchReplay = replay
		item.replayUnavailable = replayErr != nil
		o.executeQueuedCell(ctx, item, cleanupApps)
	}
}

func macSystemCaptureDevice(device contracts.Device) bool {
	return device.Platform == "ios" && device.Kind == "simulator"
}

func recordCleanupFailure(run *rundir.Run, deviceID, resource string, err error) {
	code := operationFailure(err)
	slog.Warn("run cleanup failed", "runId", run.ID(), "deviceId", deviceID, "resource", resource, "error", err)
	if writeErr := run.RecordCleanupError(deviceID, resource, code); writeErr != nil {
		slog.Error("write cleanup error", "runId", run.ID(), "error", writeErr)
	}
}

func (r *fileRun) terminateBatchApps(deviceID string, apps map[string]providers.Provider) {
	ctx := context.WithoutCancel(r.ctx)
	discovery, cancel := context.WithTimeout(ctx, time.Minute)
	device, err := r.o.Authority.LiveDevice(discovery, deviceID)
	cancel()
	if err != nil {
		recordCleanupFailure(r.run, deviceID, "app", err)
		return
	}
	started := time.Now()
	for _, appID := range slices.Sorted(maps.Keys(apps)) {
		if err := terminateManagedApp(ctx, apps[appID], device, appID); err != nil {
			recordCleanupFailure(r.run, deviceID, "app", fmt.Errorf("%w (app %s)", err, appID))
		}
	}
	r.run.RecordTiming(deviceID, rundir.TimingCleanup, time.Since(started).Milliseconds())
}

func terminateManagedApp(ctx context.Context, provider providers.Provider, device contracts.Device, appID string) error {
	manager, ok := provider.(providers.AppManager)
	if !ok {
		return errors.New("APP_MANAGEMENT_UNSUPPORTED")
	}
	// Each platform terminate command has at most a minute. Give each app
	// its own budget so one timeout cannot cancel the remaining cleanup.
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return manager.ExecuteApp(ctx, device, providers.AppRequest{Action: "terminate", AppID: appID}, batchCommands{})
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
// an iOS prepared Runner still answers its control endpoint.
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
	if live.Platform == "ios" || live.Platform == "android" {
		platform, ok := provider.(interface {
			ProbeControl(context.Context, contracts.Device) error
		})
		if !ok {
			return errors.New("DEVICE_CONTROL_PROBE_UNAVAILABLE")
		}
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		probeErr := platform.ProbeControl(probeCtx, live)
		cancel()
		return o.runProbeResult(live, probeErr)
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
		return o.runProbeResult(live, platform.ProbeControl(ctx, live))
	}
	return nil
}

func (o *Orchestrator) runProbeResult(live contracts.Device, probeErr error) error {
	if probeErr == nil {
		return nil
	}
	var protocol *providers.ProtocolError
	if providers.RunnerDeathTransport(probeErr) || errors.Is(probeErr, providers.ErrNativeBindingUnavailable) ||
		(errors.As(probeErr, &protocol) && protocol.Code == "NATIVE_SDK_CHANNEL_UNAVAILABLE") {
		o.Authority.InvalidateSession(live)
		return fmt.Errorf("DEVICE_NOT_PREPARED: prepare this device explicitly on the devices page before starting the run: %w", probeErr)
	}
	return probeErr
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
func (o *Orchestrator) ensureRunDeviceAppFresh(ctx context.Context, deviceID string, item *queuedCell) (bool, error) {
	device, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	appID := item.target.app.PackageID
	artifact := item.target.installPath(item.state.run.Root())
	if artifact == "" {
		slog.Warn("skip batch app freshness check", "deviceId", deviceID, "appId", appID, "reason", "APP_ARTIFACT_NOT_DECLARED")
		return false, nil
	}
	platform, ok := o.Providers[device.Platform]
	if !ok {
		return true, errors.New("APP_FRESHNESS_PROVIDER_MISSING")
	}
	freshness, ok := platform.(providers.AppFreshness)
	if !ok {
		return true, fmt.Errorf("APP_FRESHNESS_UNSUPPORTED platform %s does not implement the freshness contract", device.Platform)
	}
	// The batch context carries no deadline because the batch itself is bounded
	// by its cells, not by a single operation budget. iOS physical install
	// requires the admitted operation to own an immutable deadline so devicectl
	// is never asked to outlive it; five minutes matches the platform install
	// timeouts the providers already use elsewhere.
	freshCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := freshness.EnsureAppFresh(freshCtx, device, appID, artifact, batchCommands{}); err != nil {
		return true, err
	}
	return true, nil
}

func (o *Orchestrator) acquireQueuedDevice(ctx context.Context, deviceID string, state *fileRun) (func(), error) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if state.pause.Load() {
			return nil, nil
		}
		release, err := o.Authority.AcquireDevice(deviceID, state.run.ID())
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
			return nil, ErrStopping
		case <-ticker.C:
		}
	}
}

// executeQueuedCell runs every scheduled attempt for one cell. Every exit path
// leaves exactly one result row, so the batch settles the cell afterwards.
func (o *Orchestrator) executeQueuedCell(ctx context.Context, item *queuedCell, cleanupApps map[string]providers.Provider) {
	run := item.state.run
	cell := run.Cell(item.caseItem.CaseID, item.deviceID)
	for attempt := 0; attempt < run.Plan().Repeat; attempt++ {
		if ctx.Err() != nil {
			o.finishStoppedCell(item, attempt == 0)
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
		if ctx.Err() != nil {
			o.finishStoppedCell(item, attempt == 0)
			return
		}
		if err == nil && attempt > 0 && item.target.reset == "" {
			// This termination settles the previous process even if its reply
			// is lost. prepare takes responsibility again on the next attempt.
			appID := item.target.app.PackageID
			delete(cleanupApps, appID)
			err = terminateManagedApp(context.WithoutCancel(ctx), item.provider, current, appID)
			if err != nil {
				recordCleanupFailure(run, item.deviceID, "app", fmt.Errorf("%w (app %s)", err, appID))
			}
		}
		if err == nil {
			err = o.ExecuteCell(ctx, CellJob{
				Run: run, Cell: cell, Definition: item.state.definition, Test: item.test,
				Target: item.target, CasePath: item.caseItem.Path, WorkspaceID: item.state.workspace, Device: current, Provider: item.provider,
				EnsureCapture: item.ensureCapture, Capture: item.capture, BatchLogs: item.batchLogs, BatchReplay: item.batchReplay,
				cleanupApps: cleanupApps, replayUnavailable: item.replayUnavailable,
			})
		}
		// The cell has ended and this batch still holds the device write
		// lease. A cell that met a dead runner kept its original transport
		// failure; confirm the death here and rebuild through ReprepareHeld
		// so the next cell and the cleanup that terminates the App and
		// restores the phone's Wi-Fi proxy use a live session before the
		// batch releases the device. The ended cell stays failed: nothing
		// is replayed and its action result stays unknown.
		if err == nil && ctx.Err() == nil && o.runnerDeathAfterCell(ctx, current) {
			o.reprepareHeldRunner(ctx, item.deviceID)
		}
		if err != nil {
			// Finish adds the row before persisting result.json. A write failure
			// there must not append a synthetic second attempt or run a repeat.
			if _, lookupErr := run.Attempt(cell.CaseID(), item.deviceID, attempt+1); lookupErr == nil {
				return
			}
			if ctx.Err() != nil {
				o.finishStoppedCell(item, attempt == 0)
			} else {
				o.finishQueuedCell(item, rundir.StatusBlocked, operationFailure(err))
			}
			return
		}
		if attempt+1 < run.Plan().Repeat {
			switch lastCellResult(run, cell.CaseID(), item.deviceID).Status {
			case rundir.StatusBlocked, rundir.StatusCancelled:
				return
			}
		}
	}
}

// runnerDeathAfterCell reports whether the runner that served the cell that
// just ended is proven dead. It only looks at carriers with a held-lease
// rebuild path: an exited launcher is death evidence, and so is a session-less
// control hello failing with the runner-death fingerprint. A live runner
// answering, or a missing session alone, proves neither.
func (o *Orchestrator) runnerDeathAfterCell(ctx context.Context, device contracts.Device) bool {
	if ctx.Err() != nil || !providers.SupportsRunnerRecovery(device) {
		return false
	}
	if o.Authority.ExitedRunPreparation(device) != "" {
		return true
	}
	provider, ok := o.Providers[device.Platform].(interface {
		ProbeControl(context.Context, contracts.Device) error
	})
	if !ok {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return providers.RunnerDeathTransport(provider.ProbeControl(probeCtx, device))
}

// reprepareHeldRunner rebuilds a runner whose death was confirmed after a
// cell ended, under the batch's own write lease. recoverRunDevice confirms
// again under the preparation lock and rebuilds through ReprepareHeld. A
// failed rebuild is reported and left to cleanup: the ended cell's verdict
// and original error never change, and without a live session the proxy
// restore names the device as not prepared.
func (o *Orchestrator) reprepareHeldRunner(ctx context.Context, deviceID string) {
	if _, err := o.recoverRunDevice(ctx, deviceID); err != nil {
		slog.WarnContext(ctx, "runner_recovery_after_cell_failed", "deviceId", deviceID, "stage", "after_cell", "causes", operationFailure(err))
	}
}

// Between attempts the batch can replace a runner whose launcher exited or
// whose control transport proved it dead. A missing session alone proves neither.
func (o *Orchestrator) recoverRunDevice(ctx context.Context, deviceID string) (contracts.Device, error) {
	lock := o.Authority.PrepareLock(deviceID)
	lock.Lock()
	live, err := o.Authority.LiveDevice(ctx, deviceID)
	if err != nil {
		lock.Unlock()
		return contracts.Device{}, err
	}
	var probeErr error
	var exitedID string
	if providers.SupportsRunnerRecovery(live) {
		provider, ok := o.Providers[live.Platform].(interface {
			ProbeControl(context.Context, contracts.Device) error
		})
		if ok {
			probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			probeErr = provider.ProbeControl(probeCtx, live)
			cancel()
		}
		exitedID = o.Authority.ExitedRunPreparation(live)
	}
	lock.Unlock()
	var cause string
	switch {
	case exitedID != "":
		cause = "NATIVE_LAUNCHER_EXITED"
	case providers.RunnerDeathTransport(probeErr):
		// The session hello is session-less: it answers whether the runner
		// process is dead even when an invalidated session already hides
		// its identity from LiveDevice, so that proof is read before a
		// missing session is taken as an unprepared device.
		exitedID = live.PreparationID
		cause = operationFailure(probeErr)
	case live.SessionID == "":
		return contracts.Device{}, errors.New("DEVICE_NOT_PREPARED: prepare this device on the devices page first")
	default:
		return live, nil
	}
	slog.WarnContext(ctx, "runner_death_detected", "deviceId", deviceID, "preparationId", exitedID, "stage", "run_boundary", "causes", cause)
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
	o.runMu.Lock()
	held := state.parked
	state.parked = nil
	removed := o.removeQueuedRun(state.run.ID())
	o.runMu.Unlock()
	count := 0
	for _, batch := range held {
		o.finishStoppedBatch(batch)
		count += len(batch)
	}
	if count > 0 {
		_ = state.moveBatch(rundir.PhasePaused, "", count)
	}
	if len(removed) > 0 {
		o.finishStoppedBatch(removed)
		_ = state.moveBatch(rundir.StatusQueued, "", len(removed))
	}
}

func (item *queuedCell) decision(status, reason string) rundir.QueueDecision {
	return rundir.QueueDecision{
		CellRef: rundir.CellRef{CaseID: item.caseItem.CaseID, DeviceID: item.deviceID},
		Status:  status, Reason: reason,
	}
}

func (state *fileRun) finishDecisions(decisions []rundir.QueueDecision) {
	if len(decisions) == 0 {
		return
	}
	if err := state.run.FinishQueued(decisions); err != nil {
		slog.Error("finish queued batch", "runId", state.run.ID(), "error", err)
		return
	}
	state.o.publishRunRecord(state.workspace, state.run.Record())
}

func finishPendingBatch(batch []*queuedCell, status, reason string) {
	decisions := make([]rundir.QueueDecision, len(batch))
	for i, item := range batch {
		decisions[i] = item.decision(status, reason)
	}
	batch[0].state.finishDecisions(decisions)
}

func blockedReason(err error, stage string) string {
	if code := errs.CodeOf(err); code != "" {
		return code
	}
	return stage
}

// A failed prerequisite provides no business verdict for the waiting cells.
func (o *Orchestrator) failBatchBlocked(ctx context.Context, batch []*queuedCell, reason string) {
	if ctx.Err() != nil {
		o.finishStoppedBatch(batch)
		return
	}
	finishPendingBatch(batch, rundir.StatusBlocked, reason)
}

func (o *Orchestrator) finishStoppedBatch(batch []*queuedCell) {
	status, reason := stoppedCell(batch[0].state.ctx)
	if status == rundir.StatusCancelled {
		reason = rundir.ReasonNotDispatched
	}
	finishPendingBatch(batch, status, reason)
}

func (o *Orchestrator) finishStoppedCell(item *queuedCell, undispatched bool) {
	status, reason := stoppedCell(item.state.ctx)
	if undispatched && status == rundir.StatusCancelled {
		reason = rundir.ReasonNotDispatched
	}
	o.finishQueuedCell(item, status, reason)
}

func (o *Orchestrator) finishQueuedCell(item *queuedCell, status, reason string) {
	cell := item.state.run.Cell(item.caseItem.CaseID, item.deviceID)
	if err := cell.Finish(status, reason, 0); err != nil {
		slog.Error("finish queued cell", "runId", item.state.run.ID(), "error", err)
		return
	}
	o.publishQueuedCellUpdated(item)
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
