package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox-device/providers"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/netplane"
	"github.com/vilox-io/vilox/engine/internal/rundir"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// CellJob is one case × device unit handed to the step executor. The run
// scheduler owns device queues and passes a device that is ready for input.
type CellJob struct {
	Capture       cellCapture
	Run           *rundir.Run
	Cell          *rundir.Cell
	Definition    workersup.Definition
	Test          workersup.ManifestTest
	Target        cellTarget
	CasePath      string
	WorkspaceID   string
	Device        contracts.Device
	Provider      providers.Provider
	EnsureCapture func(context.Context) (string, error)
	BatchLogs     BatchLogSession
	BatchReplay   BatchReplaySession

	replayUnavailable bool
	cleanupApps       map[string]providers.Provider
}

// cellRun is the in-memory attempt behind one attemptId. It is the only state
// attempt.op needs; steps and results live in the run directory.
type cellRun struct {
	runBindings         func() (contracts.RunBindings, error)
	o                   *Orchestrator
	runID               string
	casePath            string
	workspaceID         string
	cell                *rundir.Cell
	definition          workersup.Definition
	test                workersup.ManifestTest
	device              contracts.Device
	provider            providers.Provider
	workspace           contracts.Workspace
	inputsRoot          string
	appID               string
	ensureCapture       func(context.Context) (string, error)
	attemptID           string
	execution           context.Context
	operations          sync.RWMutex
	unsettledInput      atomic.Bool
	abandonedNative     atomic.Bool
	mu                  sync.Mutex
	nextStep            int
	failures            map[int]attemptFailure
	networkObservations map[int64]bool
	flowStartSeq        *int64
	flowMu              sync.Mutex
	traceMu             sync.RWMutex
	traceClosed         bool
	observations        map[string]contracts.Observation
	rules               []netplane.Rule
	mockMu              sync.Mutex
	mocks               []mockRegistration
	recordings          map[string]*networkRecordingState
	evidence            []string
	caMu                sync.Mutex
	caChecked           bool
}

func (c *cellRun) workspaceSnapshot() WorkspaceSnapshot {
	return definitionWorkspaceSnapshot(c.definition)
}

type mockRegistration struct {
	id    string
	rules []netplane.Rule
}

// ExecuteCell runs one test on one device. It writes one steps.jsonl line per
// authored operation and one result row even when preparation fails.
func (o *Orchestrator) ExecuteCell(ctx context.Context, job CellJob) (resultErr error) {
	if job.Run == nil || job.Cell == nil {
		return errors.New("RUN_CELL_REQUIRED")
	}
	if job.Provider == nil {
		return errors.New("DEVICE_PROVIDER_REQUIRED")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	workspace, err := o.Workspace(ctx, job.WorkspaceID)
	if err != nil {
		return err
	}
	attemptID := store.ID("attempt")
	// Runs that archived their inputs resolve case data against the frozen
	// copy instead of the live workspace. The worker's runtime root and the
	// Engine-side mock, baseline and replay lookups all consume inputsRoot;
	// workspace.Root keeps pointing at the live workspace for everything
	// that is not case input, above all the application binary, which is a
	// device artifact pinned through plan.App rather than archived input.
	inputsRoot := workspace.Root
	if rundir.InputsSnapshotExists(job.Run.Dir()) {
		inputsRoot = rundir.InputsWorkspaceRoot(job.Run.Dir())
	}
	c := &cellRun{
		runBindings: sync.OnceValues(func() (contracts.RunBindings, error) {
			return rundir.ReadBindings(job.Run.Root(), job.Run.ID())
		}),
		o: o, runID: job.Run.ID(), casePath: job.CasePath, workspaceID: workspace.WorkspaceID,
		cell: job.Cell, definition: job.Definition, test: job.Test, device: job.Device,
		provider: job.Provider, workspace: workspace, appID: job.Target.app.PackageID,
		inputsRoot: inputsRoot,
		attemptID:  attemptID, observations: map[string]contracts.Observation{}, failures: map[int]attemptFailure{},
		recordings: map[string]*networkRecordingState{},
	}
	if err := job.Cell.BeginExecution(&job.Target.app); err != nil {
		return err
	}
	o.Authority.DescribeDeviceRun(c.device.DeviceID, c.runID, c.casePath, job.Cell.CaseID())
	cellRef := c.cellRef()
	o.publishRunUpdated(c.workspaceID, c.runID, rundir.StatusRunning, cellRef)
	defer func() {
		// Between cells the run still owns the device, so the last evidence
		// frame stays inspectable; only the case annotation is cleared here.
		// The batch release clears this device's run evidence.
		o.Authority.DescribeDeviceRun(c.device.DeviceID, c.runID, "", "")
	}()
	attemptStartedAt := time.Now()
	logPath := filepath.Join(job.Cell.Dir(), "device.log")
	if job.BatchLogs != nil {
		if err := job.BatchLogs.BeginAttempt(logPath); err != nil {
			job.BatchLogs = nil
			job.Cell.MarkEvidenceIncomplete()
			slog.Warn("start run device log attempt", "runId", c.runID, "caseId", job.Cell.CaseID(), "deviceId", c.device.DeviceID, "error", err)
		}
	}

	status, reason := rundir.StatusBlocked, ""
	var executeErr error
	defer func() {
		c.closeFlows()
		if o.WebViews != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			err := o.WebViews.CloseAttempt(cleanup, c.workspaceID, c.attemptID)
			cancel()
			if err != nil {
				recordCleanupFailure(job.Run, c.device.DeviceID, "webview", err)
			}
		}
		c.dropEvidence()
		c.traceMu.Lock()
		c.traceClosed = true
		c.traceMu.Unlock()
		if job.BatchLogs != nil {
			if err := job.BatchLogs.FinishAttempt(logPath); err != nil {
				job.Cell.MarkEvidenceIncomplete()
				slog.Warn("finish run device log attempt", "runId", c.runID, "caseId", job.Cell.CaseID(), "deviceId", c.device.DeviceID, "error", err)
			}
		}
		if ctx.Err() != nil && (status == rundir.StatusBlocked || status == rundir.StatusCancelled) {
			status, reason = stoppedCell(ctx)
			if status == rundir.StatusBlocked {
				job.Cell.MarkEvidenceIncomplete()
			}
		}
		finalStatus, finalReason, failedStep := c.stepVerdict(status, reason)
		if finalStatus == rundir.StatusFailed {
			job.saveFailureReplay(attemptStartedAt)
		}
		// Recovery may replace the session. End this attempt's capture, logs
		// and replay window first, while the batch still holds the device.
		if errors.Is(executeErr, workersup.ErrWorkerTimedOut) || c.abandonedNative.Load() {
			if err := o.recoverNativeExecution(c); err != nil {
				o.Authority.InvalidateSession(c.device)
				recordCleanupFailure(job.Run, c.device.DeviceID, "session", err)
			}
		}
		if err := job.Cell.Finish(finalStatus, finalReason, failedStep); err != nil {
			resultErr = err
			slog.Error("finish run cell", "runId", c.runID, "caseId", job.Cell.CaseID(), "deviceId", c.device.DeviceID, "error", err)
		} else {
			o.publishRunUpdated(c.workspaceID, c.runID, job.Run.Record().Status, cellRef)
		}
	}()

	if ctx.Err() != nil {
		return nil
	}
	if o.Net != nil {
		captureCtx, stopCapture := context.WithCancel(ctx)
		defer stopCapture()
		if err := c.configureCapture(captureCtx, job); err != nil {
			reason = operationFailure(err)
			return nil
		}
	}
	if err := c.prepare(ctx, job.Target, job.cleanupApps); err != nil {
		reason = operationFailure(err)
		return nil
	}
	if ctx.Err() != nil {
		return nil
	}
	timeout := cellTimeout(c.test)
	execution, cancel := context.WithTimeout(ctx, timeout)
	c.execution = execution
	o.stepTraces.Store(attemptID, c)
	result, executeErr := o.Workers.ExecuteAttempt(execution, c.definition, c.workspaceID, c.inputsRoot, c.test.TestID, attemptID,
		c.device.DeviceID, c.device.Platform, c.device.Kind, c.appID, timeout)
	// A stopped worker can leave HTTP handlers finishing their last step.
	// Close admission and wait for their writes before releasing evidence.
	o.stepTraces.Delete(attemptID)
	cancel()
	c.operations.Lock()
	c.operations.Unlock()
	failures, failureErr := authorFailures(result)
	var authorErr *workersup.AuthorError
	if len(failures) == 0 && errors.As(executeErr, &authorErr) {
		failures = authorErr.Failures
	}
	if len(failures) > 0 {
		if raw, err := json.MarshalIndent(failures, "", "  "); err == nil {
			if _, writeErr := job.Cell.File("failures.json", raw); writeErr != nil {
				job.Cell.MarkEvidenceIncomplete()
				slog.Warn("write attempt failures", "runId", c.runID, "caseId", job.Cell.CaseID(), "deviceId", c.device.DeviceID, "error", writeErr)
			}
		}
	}
	switch {
	case ctx.Err() != nil:
		status, reason = rundir.StatusCancelled, "CANCELLED"
	case errors.Is(executeErr, workersup.ErrWorkerTimedOut):
		status, reason = rundir.StatusFailed, "WORKER_TIMED_OUT"
	case failureErr != nil:
		status, reason = rundir.StatusFailed, operationFailure(failureErr)
	case executeErr != nil:
		status, reason = rundir.StatusFailed, operationFailure(executeErr)
	case len(failures) > 0:
		status, reason = rundir.StatusFailed, failures[0].Code
	default:
		status, reason = rundir.StatusPassed, ""
	}
	if status == rundir.StatusFailed && reason == "" {
		reason = "STEP_FAILED"
	}
	return nil
}

func (job CellJob) saveFailureReplay(started time.Time) {
	if job.replayUnavailable {
		job.Cell.MarkEvidenceIncomplete()
		return
	}
	if job.BatchReplay == nil {
		return // Replay disabled or unsupported on this device.
	}
	mp4 := filepath.Join(job.Cell.Dir(), "replay.mp4")
	meta := filepath.Join(job.Cell.Dir(), "replay.json")
	saved, err := job.BatchReplay.SaveFailure(started, mp4, meta)
	if !saved || err != nil {
		job.Cell.MarkEvidenceIncomplete()
	}
	if err != nil {
		job.Run.ReportWriteError(err)
		slog.Warn("write failure replay video", "runId", job.Run.ID(), "caseId", job.Cell.CaseID(), "deviceId", job.Device.DeviceID, "error", err)
	}
}

// attemptFor returns the in-memory cell for one worker operation.
func (o *Orchestrator) attemptFor(attemptID string) (*cellRun, error) {
	value, ok := o.stepTraces.Load(attemptID)
	if !ok {
		return nil, errors.New("ATTEMPT_NOT_RUNNING")
	}
	return value.(*cellRun), nil
}

func (c *cellRun) prepare(ctx context.Context, target cellTarget, cleanupApps map[string]providers.Provider) error {
	mode := target.reset
	if err := ctx.Err(); err != nil {
		return err
	}
	// Reset can change the app even on failure. With no reset the worker
	// takes it over here. Recording prefixes have no batch cleanup.
	if cleanupApps != nil {
		cleanupApps[c.appID] = c.provider
	}
	if mode == "" {
		return nil
	}
	started := time.Now()
	err := c.provider.Reset(ctx, c.device, providers.ResetRequest{Mode: mode, App: c.appID, Artifact: target.installPath(c.workspace.Root)})
	c.recordPrepareTiming(started)
	return err
}

func (c *cellRun) cellRef() rundir.CellRef {
	return rundir.CellRef{CaseID: c.cell.CaseID(), DeviceID: c.cell.DeviceID()}
}

func (c *cellRun) publishTrace(trace string) {
	if c.o == nil || c.o.Store == nil || c.cell == nil {
		return
	}
	c.traceMu.RLock()
	defer c.traceMu.RUnlock()
	if c.traceClosed {
		return
	}
	data := map[string]any{
		"runId":  c.runID,
		"status": rundir.StatusRunning,
		"cell":   c.cellRef(),
		"trace":  trace,
	}
	if err := c.o.Store.Append(context.Background(), c.workspaceID, "run.updated", c.runID, data); err != nil {
		slog.Warn("run trace event append failed", "runId", c.runID, "cell", data["cell"], "trace", trace, "error", err)
	}
}

func (c *cellRun) archiveFlow(flow netplane.Flow) {
	// Setup rollback can detach the route before the normal attempt teardown.
	// Attribute unfinished requests as their frozen records arrive.
	if flow.Incomplete && flow.Error == netplane.AttemptEndedWhilePending {
		c.cell.MarkEvidenceIncomplete()
	}
	c.flowMu.Lock()
	summary, err := json.Marshal(flow.Summary())
	if err != nil {
		c.flowMu.Unlock()
		c.cell.MarkEvidenceIncomplete()
		slog.Error("encode run flow summary", "runId", c.runID, "flowId", flow.FlowID, "error", err)
		return
	}
	detail, detailErr := flow.MarshalArtifact()
	if detailErr != nil {
		c.cell.MarkEvidenceIncomplete()
		slog.Error("encode run flow detail", "runId", c.runID, "flowId", flow.FlowID, "error", detailErr)
	}
	err = c.cell.WriteFlow(flow.FlowID, summary, detail)
	c.cell.Run().ReportWriteError(err)
	c.flowMu.Unlock()
	if err != nil {
		c.cell.MarkEvidenceIncomplete()
		slog.Error("write run flow", "runId", c.runID, "flowId", flow.FlowID, "error", err)
		return
	}
	c.publishTrace("flows")
}

func (c *cellRun) closeFlows() {
	if c.o.Net != nil {
		c.o.Net.EndCaptureAttempt(c.device.DeviceID, c.attemptID)
	}
}

func (c *cellRun) flowStart() (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flowStartSeq == nil {
		return 0, errors.New("NETWORK_CAPTURE_NOT_STARTED: 本次执行尚未采集流量，请在触发请求前声明 requires: { report: \"network\" } 或启动网络录制")
	}
	return *c.flowStartSeq, nil
}

func (c *cellRun) putEvidence(kind string, body []byte) (contracts.EvidenceItem, error) {
	if c.o.Evidence == nil {
		return contracts.EvidenceItem{}, errors.New("EVIDENCE_STORE_UNAVAILABLE")
	}
	item, err := c.o.Evidence.Put(context.Background(), c.workspaceID, kind, body)
	if err != nil {
		return contracts.EvidenceItem{}, err
	}
	c.mu.Lock()
	c.evidence = append(c.evidence, item.EvidenceID)
	c.mu.Unlock()
	return item, nil
}

func (c *cellRun) dropEvidence() {
	if c.o.Evidence == nil {
		return
	}
	c.mu.Lock()
	ids := c.evidence
	c.evidence = nil
	c.mu.Unlock()
	for _, id := range ids {
		c.o.Evidence.Delete(id)
	}
}

func lastFlowSeq(flows []netplane.FlowSummary) int64 {
	var last int64
	for _, flow := range flows {
		if flow.Seq > last {
			last = flow.Seq
		}
	}
	return last
}

func cellTimeout(test workersup.ManifestTest) time.Duration {
	if test.Options.TimeoutMs > 0 {
		return time.Duration(test.Options.TimeoutMs) * time.Millisecond
	}
	return 3 * time.Minute
}

// A stopped native session cannot accept new input. Drain the old SDK
// operation before publishing a replacement under the same device lease.
func (o *Orchestrator) recoverNativeExecution(c *cellRun) error {
	platform, ok := o.Providers[c.device.Platform].(interface {
		StopSession(context.Context, contracts.Device) (string, error)
		OpenSession(context.Context, contracts.Device) (contracts.NativeHello, error)
		DrainSession(context.Context, contracts.Device) error
	})
	if !ok || c.device.SessionID == "" {
		return errors.New("NATIVE_SESSION_UNAVAILABLE")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	state, err := platform.StopSession(ctx, c.device)
	if err != nil {
		return err
	}
	if state != "stopped" {
		if err := platform.DrainSession(ctx, c.device); err != nil {
			return err
		}
	}
	hello, err := platform.OpenSession(ctx, c.device)
	if err != nil {
		return err
	}
	_, err = o.Authority.ReplacePreparedSession(c.device, hello)
	return err
}

func authorFailures(result map[string]any) ([]contracts.AuthorFailure, error) {
	if result == nil || result["failures"] == nil {
		return nil, nil
	}
	raw, err := json.Marshal(result["failures"])
	if err != nil {
		return nil, errors.New("AUTHOR_FAILURES_INVALID")
	}
	var failures []contracts.AuthorFailure
	if err := contracts.DecodeJSON(raw, &failures); err != nil {
		return nil, errors.New("AUTHOR_FAILURES_INVALID")
	}
	return failures, nil
}

func operationFailure(err error) string {
	code := errs.CodeOf(err)
	if code == "" {
		return "OPERATION_FAILED"
	}
	return code
}

// The batch owns the endpoint. An optional UI cell has no route of its
// own until a network operation asks for one. The borrowed proxy therefore
// passes through its traffic even if another cell started capture earlier.
func (c *cellRun) configureCapture(ctx context.Context, job CellJob) error {
	c.rules = job.Capture.rules
	net := c.o.Net
	open := sync.OnceValue(func() error {
		// Eager capture precedes the worker deadline. A lazy route must
		// observe that deadline directly, even before an AfterFunc runs.
		captureCtx := ctx
		if c.execution != nil {
			captureCtx = c.execution
		}
		if job.Capture.requiresDeviceCA {
			if reason := c.checkCaptureCA(captureCtx); reason != "" {
				return errors.New(reason)
			}
		}
		seq, err := net.BeginCaptureAttempt(captureCtx, c.workspaceID, c.device, c.attemptID, job.Capture.route, c.archiveFlow)
		if err != nil {
			return err
		}
		c.mu.Lock()
		c.flowStartSeq = &seq
		c.mu.Unlock()
		return nil
	})
	c.ensureCapture = func(stepCtx context.Context) (string, error) {
		// Lazy network operations arrive on independent worker RPC contexts.
		// Stop an outstanding gate wait or setup when the attempt ends.
		if c.execution != nil {
			if err := c.execution.Err(); err != nil {
				return "", err
			}
			setup, cancel := context.WithCancel(stepCtx)
			defer cancel()
			stop := context.AfterFunc(c.execution, cancel)
			defer stop()
			stepCtx = setup
		}
		proxy, err := job.EnsureCapture(stepCtx)
		if err != nil {
			return "", err
		}
		if err := stepCtx.Err(); err != nil {
			return "", err
		}
		return proxy, open()
	}
	if job.Capture.required || net.ManualCaptureActive(c.device.DeviceID) {
		_, err := c.ensureCapture(ctx)
		return err
	}
	return nil
}

// Concurrent lazy network operations share the same per-attempt CA check.
func (c *cellRun) checkCaptureCA(ctx context.Context) string {
	c.caMu.Lock()
	defer c.caMu.Unlock()
	if c.caChecked {
		return ""
	}
	ca, err := c.o.Net.CaptureReadiness(ctx, c.device, true)
	if err != nil {
		return "HOST_CA_UNAVAILABLE: " + err.Error()
	}
	if ca.Status == "needs_setup" {
		return "CA_NOT_INSTALLED: 设备未安装 Vilox 抓包证书，请执行 vilox capture ca --device-id " + c.device.DeviceID
	}
	c.caChecked = true
	return ""
}
