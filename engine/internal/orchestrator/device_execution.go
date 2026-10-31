package orchestrator

import (
	"context"
	"errors"
	"log/slog"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
)

func (o *Orchestrator) executionDevice(ctx context.Context, device string) (contracts.Device, error) {
	d, err := o.Authority.Device(ctx, device)
	if err != nil {
		return d, err
	}
	d, err = o.Authority.ConfirmControl(ctx, d)
	if err != nil {
		return d, err
	}
	if d.Readiness["program"].Status != "ready" {
		return d, errors.New("NATIVE_TRANSPORT_NOT_REATTACHED")
	}
	return d, nil
}

// One device owns preparation through finalization. The run coordinates these
// independent lanes; it never rolls back another device because this one is
// busy or its selected network session cannot be borrowed.
func (o *Orchestrator) executeRunDevice(ctx context.Context, run contracts.Run, definition workersup.Definition,
	plan RunPlan, device string, applicable map[string]bool) (verdicts []contracts.Verdict, cleanupFailure *contracts.ResourceClosure) {
	fail := func(stage string, cause error) bool {
		verdict := contracts.Verdict{Headline: "incomplete", ExitCode: 3,
			Reasons: []string{"device_" + stage + "_failed"}, Flags: []string{}}
		recordErr := o.recordRunDeviceFailure(ctx, run, device, stage, cause)
		if recordErr != nil {
			slog.ErrorContext(ctx, "Run device failure could not be recorded", "runId", run.RunID,
				"deviceId", device, "stage", stage, "cause", cause, "recordError", recordErr)
			verdict = contracts.Verdict{Headline: "undetermined", ExitCode: 2,
				Reasons: []string{"run_device_failure_not_durable"}, Flags: []string{}}
		}
		verdicts = append(verdicts, verdict)
		return recordErr == nil
	}
	var hold contracts.Hold
	defer func() {
		if hold.HoldID == "" {
			return
		}
		_ = o.retireDeviceExecution(context.Background(), run.WorkspaceID, hold)
		cleanupFailure = o.closeRunDevice(context.Background(), run, device, hold)
	}()
	deviceCtx, releaseContext, err := o.deviceExecutionContext(ctx, run, device)
	// End the active loop before its finalizer takes the completion gate. An
	// external reset may be waiting for this exact loop while holding that gate.
	defer releaseContext()
	if err != nil {
		fail("admission", err)
		return
	}
	if deviceCtx.Err() != nil {
		return
	}
	acquired, err := o.Authority.Acquire(deviceCtx, run.WorkspaceID, device, run.RunID, "run")
	if err != nil {
		fail("admission", err)
		return
	}
	hold = acquired
	if err = o.recordRunHold(context.Background(), run, hold); err != nil {
		fail("admission", err)
		return
	}
	d, err := o.executionDevice(deviceCtx, device)
	if err != nil {
		fail("control", err)
		return
	}
	targetMatches := false
	for _, cell := range plan.Cells {
		if cell.DeviceID == device && cell.Platform == d.Platform && cell.RuntimeKind == d.Kind {
			targetMatches = true
			break
		}
	}
	if !targetMatches {
		fail("target", errors.New("RUN_TARGET_RUNTIME_CHANGED"))
		return
	}
	network := attemptNetwork{}
	if sessionID := run.NetworkSessions[device]; sessionID != "" {
		network.sessionID, network.admissionError = o.Net.Borrow(deviceCtx, run.WorkspaceID, sessionID, device, run.RunID)
		if network.admissionError != nil {
			if !fail("network", network.admissionError) {
				return
			}
			// The failure is delivered to network-dependent attempts. Native
			// work on this same device still has its own valid execution owner.
		}
	}
	if deviceCtx.Err() != nil {
		return
	}
	if err = o.installOnce(deviceCtx, run, d, hold, definition); err != nil {
		fail("install", err)
		return
	}
	for _, test := range definition.Manifest {
		if !applicable[test.TestID] {
			continue
		}
		if !o.runCase(deviceCtx, run, definition, test, d, hold, network) {
			return
		}
		if deviceCtx.Err() != nil {
			return
		}
		current, err := o.Authority.Device(deviceCtx, device)
		if err != nil || current.Fenced {
			return
		}
	}
	return
}
