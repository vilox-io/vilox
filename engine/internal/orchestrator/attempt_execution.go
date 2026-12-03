package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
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
	Run        *rundir.Run
	Cell       *rundir.Cell
	Definition workersup.Definition
	Test       workersup.ManifestTest
	CasePath   string
	Device     contracts.Device
	Provider   providers.Provider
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
	attemptID    string
	sequence     atomic.Int64
	mu           sync.Mutex
	nextStep     int
	failedStep   int
	lastFailed   int
	reason       string
	canceled     bool
	flowSeq      int64
	flows        []netplane.FlowSummary
	flowOnce     sync.Once
	flowCancel   context.CancelFunc
	flowsDone    chan struct{}
	observations map[string]contracts.Observation
	rules        []netplane.Rule
	mocks        []mockRegistration
	evidence     []string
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
	workspace, err := o.Workspace(ctx, job.Definition.WorkspaceID)
	if err != nil {
		return err
	}
	attemptID := store.ID("attempt")
	c := &cellRun{
		o: o, runID: job.Run.ID(), casePath: job.CasePath, workspaceID: workspace.WorkspaceID,
		cell: job.Cell, definition: job.Definition, test: job.Test, device: job.Device,
		provider: job.Provider, workspace: workspace, appID: frozenApp(job.Definition, job.Device.Platform, job.Device.Kind),
		attemptID: attemptID, flowsDone: make(chan struct{}), observations: map[string]contracts.Observation{},
	}
	job.Cell.Begin()
	o.stepTraces.Store(attemptID, c)
	defer o.stepTraces.Delete(attemptID)

	status, reason := rundir.StatusFailed, ""
	defer func() {
		c.closeFlows(context.WithoutCancel(ctx))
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
		if _, err := o.Net.EnsureDevice(ctx, c.device); err != nil {
			reason = "CAPTURE_UNAVAILABLE"
			return nil
		}
		o.Net.SetDeviceMocks(c.device.DeviceID, rules)
		c.rules = rules
		defer o.Net.ClearDeviceMocks(c.device.DeviceID)
		c.flowSeq = lastFlowSeq(o.Net.FlowsSince(c.device.DeviceID, 0))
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
	result, executeErr := o.Workers.ExecuteAttempt(execution, c.definition, c.test.TestID, attemptID,
		c.device.DeviceID, c.device.Platform, c.device.Kind, false, timeout)
	failures, failureErr := authorFailures(result)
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
	if status == rundir.StatusFailed {
		if o.deviceGone(ctx, c.device.DeviceID) {
			reason = "DEVICE_DISCONNECTED"
		}
		if c.lastFailed != 0 {
			c.failedStep = c.lastFailed
		}
	} else {
		// A dialog recovery retry can leave an earlier failed step behind. The
		// worker's completed result wins; the cell did not fail.
		c.failedStep = 0
	}
	return nil
}

// deviceGone distinguishes a transport loss from an authored failure. A
// disconnected device is reported with its own reason so the scheduler can
// requeue this cell once after the device returns.
func (o *Orchestrator) deviceGone(ctx context.Context, deviceID string) bool {
	if o.Authority == nil {
		return false
	}
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := o.Authority.LiveDevice(check, deviceID)
	return err != nil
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
	artifact := resetArtifact(c.o, c.definition, c.device)
	if mode == "reinstall" && artifact == "" {
		return errors.New("REINSTALL_ARTIFACT_REQUIRED")
	}
	_, err := c.provider.Reset(ctx, c.device, providers.ResetRequest{Mode: mode, App: c.appID, Artifact: artifact})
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
			for _, flow := range c.o.Net.FlowsSince(c.device.DeviceID, c.flowStart()) {
				c.mu.Lock()
				c.flows = append(c.flows, flow)
				if flow.Seq > c.flowSeq {
					c.flowSeq = flow.Seq
				}
				c.mu.Unlock()
			}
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
				break
			}
			for _, flow := range c.o.Net.FlowsSince(c.device.DeviceID, c.flowStart()) {
				c.mu.Lock()
				c.flows = append(c.flows, flow)
				if flow.Seq > c.flowSeq {
					c.flowSeq = flow.Seq
				}
				c.mu.Unlock()
			}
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
	return c.flowSeq
}

// putEvidence keeps model/attachment bytes only for the life of this cell.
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
