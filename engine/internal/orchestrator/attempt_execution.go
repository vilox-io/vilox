package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/rundir"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

// CellJob is one case × device unit handed to the step executor. The run
// scheduler owns device queues and passes a device that is ready for input.
type CellJob struct {
	Run         *rundir.Run
	Cell        *rundir.Cell
	Definition  workersup.Definition
	Test        workersup.ManifestTest
	CasePath    string
	WorkspaceID string
	Device      contracts.Device
	Provider    providers.Provider
}

// cellRun is the in-memory attempt behind one attemptId. It is the only state
// attempt.op needs; steps and results live in the run directory.
type cellRun struct {
	o            *Orchestrator
	runID        string
	casePath     string
	workspaceID  string
	cell         *rundir.Cell
	definition   workersup.Definition
	test         workersup.ManifestTest
	device       contracts.Device
	provider     providers.Provider
	workspace    contracts.Workspace
	appID        string
	appPath      string
	attemptID    string
	mu           sync.Mutex
	nextStep     int
	failedStep   int
	flowStartSeq int64
	flowSeq      int64
	flows        []netplane.FlowSummary
	flowOnce     sync.Once
	flowCancel   context.CancelFunc
	flowsDone    chan struct{}
	observations map[string]contracts.Observation
	rules        []netplane.Rule
	mocks        []mockRegistration
	recordings   map[string]*networkRecordingState
	evidence     []string
	caChecked    bool
}

func (c *cellRun) workspaceSnapshot() WorkspaceSnapshot {
	raw, err := json.Marshal(c.definition.Config["workspaceSnapshot"])
	if err != nil {
		return WorkspaceSnapshot{}
	}
	var snapshot WorkspaceSnapshot
	if json.Unmarshal(raw, &snapshot) != nil {
		return WorkspaceSnapshot{}
	}
	return snapshot
}

type mockRegistration struct {
	id    string
	rules []netplane.Rule
}

// ExecuteCell runs one test on one device. It writes one steps.jsonl line per
// authored operation and one result row even when preparation fails.
func (o *Orchestrator) ExecuteCell(ctx context.Context, job CellJob) error {
	if job.Run == nil || job.Cell == nil {
		return errors.New("RUN_CELL_REQUIRED")
	}
	if job.Provider == nil {
		return errors.New("DEVICE_PROVIDER_REQUIRED")
	}
	workspace, err := o.Workspace(ctx, job.WorkspaceID)
	if err != nil {
		return err
	}
	attemptID := store.ID("attempt")
	c := &cellRun{
		o: o, runID: job.Run.ID(), casePath: job.CasePath, workspaceID: workspace.WorkspaceID,
		cell: job.Cell, definition: job.Definition, test: job.Test, device: job.Device,
		provider: job.Provider, workspace: workspace, appID: frozenApp(job.Definition, job.Device.Platform, job.Device.Kind),
		appPath:   job.Run.Plan().App.Path,
		attemptID: attemptID, flowsDone: make(chan struct{}), observations: map[string]contracts.Observation{},
		recordings: map[string]*networkRecordingState{},
	}
	job.Cell.Begin()
	o.Authority.DescribeDeviceRun(c.device.DeviceID, c.runID, c.casePath, job.Cell.CaseID())
	defer func() {
		// Between cells the run still owns the device, so the last evidence
		// frame stays inspectable; only the case annotation is cleared here.
		// The batch release clears this device's run evidence.
		o.Authority.DescribeDeviceRun(c.device.DeviceID, c.runID, "", "")
	}()
	if o.RecordLogs != nil {
		stopLogs, err := o.RecordLogs(ctx, c.device.DeviceID, filepath.Join(job.Cell.Dir(), "device.log"))
		if err != nil {
			slog.Warn("start run device log", "runId", c.runID, "caseId", job.Cell.CaseID(), "deviceId", c.device.DeviceID, "error", err)
		} else {
			defer stopLogs()
		}
	}
	o.stepTraces.Store(attemptID, c)
	defer o.stepTraces.Delete(attemptID)

	status, reason := rundir.StatusFailed, ""
	defer func() {
		c.closeFlows(context.WithoutCancel(ctx))
		if o.WebViews != nil {
			if err := o.WebViews.CloseAttempt(context.WithoutCancel(ctx), c.workspaceID, c.attemptID); err != nil {
				slog.Warn("close attempt webviews", "runId", c.runID, "caseId", job.Cell.CaseID(), "deviceId", c.device.DeviceID, "error", err)
			}
		}
		c.dropEvidence()
		if err := job.Cell.Finish(status, reason, c.failedStep); err != nil {
			slog.Error("finish run cell", "runId", c.runID, "caseId", job.Cell.CaseID(), "deviceId", c.device.DeviceID, "error", err)
		}
	}()

	if c.appID == "" {
		reason = "WORKSPACE_APP_NOT_DECLARED"
		return nil
	}
	rules, err := networkRules(ctx, c.definition, c.test)
	if err != nil {
		reason = operationFailure(err)
		return nil
	}
	if o.Net != nil {
		if err := o.Net.SetWorkspace(ctx, c.workspaceID); err != nil {
			reason = operationFailure(err)
			return nil
		}
		if captureInUse(c.workspace, c.test, rules) {
			if caReason := caNotInstalled(ctx, o.Net, c.device); caReason != "" {
				reason = caReason
				return nil
			}
			c.caChecked = true
		}
		if _, err := o.Net.EnsureDevice(ctx, c.device); err != nil {
			reason = errs.CodeOf(err)
			if reason == "" {
				reason = "CAPTURE_UNAVAILABLE"
			}
			return nil
		}
		c.flowStartSeq = lastFlowSeq(o.Net.FlowsSince(c.device.DeviceID, 0))
		o.Net.SetAttemptMocks(c.device.DeviceID, c.attemptID, rules)
		c.rules = rules
		defer o.Net.ClearDeviceMocks(c.device.DeviceID)
		c.flowSeq = c.flowStartSeq
		flowCtx, cancelFlows := context.WithCancel(ctx)
		c.flowCancel = cancelFlows
		go c.pollFlows(flowCtx)
	}
	if err := c.prepare(ctx); err != nil {
		reason = operationFailure(err)
		return nil
	}
	timeout := cellTimeout(c.test)
	execution, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, executeErr := o.Workers.ExecuteAttempt(execution, c.definition, c.workspaceID, c.workspace.Root, c.test.TestID, attemptID,
		c.device.DeviceID, c.device.Platform, c.device.Kind, timeout)
	failures, failureErr := authorFailures(result)
	if len(failures) > 0 {
		if raw, err := json.MarshalIndent(failures, "", "  "); err == nil {
			if _, writeErr := job.Cell.File("failures.json", raw); writeErr != nil {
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
	if status != rundir.StatusFailed {
		c.failedStep = 0
	}
	return nil
}

// attemptFor returns the in-memory cell for one worker operation.
func (o *Orchestrator) attemptFor(attemptID string) (*cellRun, error) {
	value, ok := o.stepTraces.Load(attemptID)
	if !ok {
		return nil, errors.New("ATTEMPT_NOT_RUNNING")
	}
	return value.(*cellRun), nil
}

func (c *cellRun) prepare(ctx context.Context) error {
	mode := c.test.Options.Reset[c.device.Platform]
	if mode == "" {
		return nil
	}
	artifact := resetArtifact(c.definition, c.device, c.workspace.Root, c.appPath)
	if mode == "reinstall" && artifact == "" {
		return errors.New("REINSTALL_ARTIFACT_REQUIRED")
	}
	err := c.provider.Reset(ctx, c.device, providers.ResetRequest{Mode: mode, App: c.appID, Artifact: artifact})
	return err
}

func (c *cellRun) pollFlows(ctx context.Context) {
	defer close(c.flowsDone)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if c.o.Net == nil {
				return
			}
			c.mu.Lock()
			after := c.flowSeq
			c.mu.Unlock()
			flows := c.o.Net.FlowsSince(c.device.DeviceID, after)
			c.mu.Lock()
			for _, flow := range flows {
				c.flows = append(c.flows, flow)
				if flow.Seq > c.flowSeq {
					c.flowSeq = flow.Seq
				}
			}
			c.mu.Unlock()
		}
	}
}

// closeFlows waits for the poller and writes the cell's flow summary. It is
// safe to call once; ExecuteCell always calls it after the worker returns.
func (c *cellRun) closeFlows(ctx context.Context) {
	c.flowOnce.Do(func() {
		if c.flowCancel != nil {
			c.flowCancel()
		}
		if c.o.Net != nil && c.flowCancel != nil {
			select {
			case <-c.flowsDone:
			case <-ctx.Done():
			}
			c.mu.Lock()
			after := c.flowSeq
			c.mu.Unlock()
			flows := c.o.Net.FlowsSince(c.device.DeviceID, after)
			c.mu.Lock()
			for _, flow := range flows {
				c.flows = append(c.flows, flow)
				if flow.Seq > c.flowSeq {
					c.flowSeq = flow.Seq
				}
			}
			c.mu.Unlock()
		}
		c.mu.Lock()
		flows := append([]netplane.FlowSummary{}, c.flows...)
		c.mu.Unlock()
		var body bytes.Buffer
		for _, flow := range flows {
			raw, err := json.Marshal(flow)
			if err != nil {
				continue
			}
			body.Write(raw)
			body.WriteByte('\n')
		}
		if _, err := c.cell.File("flows.jsonl", body.Bytes()); err != nil {
			slog.Error("write run flows", "runId", c.runID, "caseId", c.cell.CaseID(), "deviceId", c.device.DeviceID, "error", err)
		}
	})
}

func (c *cellRun) flowStart() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.flowStartSeq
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

// caNotInstalled reports why capture cannot start, or "" when the device is
// known to trust the Vilox CA or its trust store cannot be read.
func caNotInstalled(ctx context.Context, n *netplane.Netplane, device contracts.Device) string {
	ca := n.CAReadiness(ctx, device)
	if ca.Status != "needs_setup" {
		return ""
	}
	detail := strings.TrimPrefix(ca.Basis, "CA_NOT_INSTALLED: ")
	return "CA_NOT_INSTALLED: 设备未安装 Vilox 抓包证书（" + detail + "）。先执行：vilox capture ca --device-id " + device.DeviceID
}
