package orchestrator

import (
	"context"
	"errors"
	"log/slog"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/providers"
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

// A run starts an executor the previous run stopped. Reports whether it resumed one.
func (o *Orchestrator) startExecution(ctx context.Context, workspace, device string) (bool, error) {
	_, err := o.executionDevice(ctx, device)
	if !errors.Is(err, providers.ErrNativeExecutionStopped) {
		return false, err
	}
	stopped, err := o.Authority.Device(ctx, device)
	if err != nil {
		return false, err
	}
	if _, err = o.Authority.ResumeExecution(ctx, workspace, stopped); err != nil {
		return false, err
	}
	_, err = o.executionDevice(ctx, device)
	return true, err
}

// One device owns preparation through finalization. The run coordinates these
// independent lanes; it never rolls back another device because this one is
// busy or its selected network session cannot be borrowed.
func (o *Orchestrator) executeRunDevice(ctx context.Context, run contracts.Run, definition workersup.Definition,
	plan RunPlan, device string, minimumRevision int64) (verdicts []contracts.Verdict, cleanupFailure error) {
	fail := func(stage string, cause error) {
		recordErr := o.recordRunDeviceFailure(ctx, run, device, stage, cause)
		if recordErr != nil {
			slog.ErrorContext(ctx, "Run device failure could not be recorded", "runId", run.RunID,
				"deviceId", device, "stage", stage, "cause", cause, "recordError", recordErr)
			verdicts = append(verdicts, contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"run_device_failure_not_durable"}, Flags: []string{}})
		}
		// Candidate preparation history remains in Run.DeviceFailures. The frozen
		// cells and original attempts decide coverage.
	}
	if _, _, pending, err := o.nextRunCell(ctx, run, plan, device, minimumRevision); err != nil {
		fail("assignment", err)
		return
	} else if !pending {
		return
	}
	var hold contracts.Hold
	defer func() {
		if hold.HoldID == "" {
			return
		}
		_ = o.closeDeviceWebResources(context.Background(), run.WorkspaceID, hold)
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
	var resumed bool
	resumed, err = o.startExecution(deviceCtx, run.WorkspaceID, device)
	if err == nil && resumed {
		hold, err = o.Authority.Hold(deviceCtx, hold.HoldID, run.WorkspaceID)
	}
	if err != nil {
		fail("control", err)
		return
	}
	d, admittedHold, err := o.Authority.AdmitRunExecution(deviceCtx, run.WorkspaceID, run.RunID, hold)
	if err != nil {
		fail("control", err)
		return
	}
	hold = admittedHold
	targetMatches := false
	for _, cell := range plan.Cells {
		if cell.Platform == d.Platform && cell.RuntimeKind == d.Kind {
			targetMatches = true
			break
		}
	}
	if !targetMatches {
		fail("target", errors.New("RUN_TARGET_RUNTIME_CHANGED"))
		return
	}
	if _, _, pending, err := o.nextRunCell(deviceCtx, run, plan, device, minimumRevision); err != nil {
		fail("assignment", err)
		return
	} else if !pending {
		return
	}
	network := attemptNetwork{}
	if sessionID := run.NetworkSessions[device]; sessionID != "" {
		if _, err := o.Net.ValidateCaptureSelection(deviceCtx, run.WorkspaceID, sessionID, device, run.DefinitionHash, frozenApp(definition, d.Platform)); err != nil {
			fail("network", err)
			return
		}
		borrowed, err := o.Net.Borrow(deviceCtx, run.WorkspaceID, sessionID, device, run.RunID)
		if err != nil {
			fail("network", err)
			return
		}
		network.sessionID = borrowed
	}
	if deviceCtx.Err() != nil {
		return
	}
	if err = o.installOnce(deviceCtx, run, d, hold, definition); err != nil {
		fail("install", err)
		return
	}
	for {
		cell, assignment, exists, err := o.nextRunCell(deviceCtx, run, plan, device, minimumRevision)
		if err != nil {
			fail("assignment", err)
			return
		}
		if !exists {
			return
		}
		if cell.Platform != d.Platform || cell.RuntimeKind != d.Kind || cell.RequiredDeviceID != "" && cell.RequiredDeviceID != d.DeviceID {
			fail("target", errors.New("RUN_TARGET_RUNTIME_CHANGED"))
			return
		}
		// A connection can change between cases. Keep this cell in the queue
		// until its borrowed environment can admit input on the current carrier.
		if network.sessionID != "" {
			err := o.Net.ValidateSessionSelection(deviceCtx, run.WorkspaceID, network.sessionID, device)
			if errs.HasCode(err, "DEVICE_NOT_PRESENT") {
				// Refresh only this device before discarding the untouched queue.
				// Discovery does not replace the pinned carrier. Admission still
				// requires the original session's identity, boot and live route.
				if _, refreshErr := o.Authority.List(deviceCtx, true, device); refreshErr != nil {
					err = errors.Join(err, refreshErr)
				} else {
					err = o.Net.ValidateSessionSelection(deviceCtx, run.WorkspaceID, network.sessionID, device)
				}
			}
			if errs.HasCode(err, "DEVICE_CARRIER_REBINDING") && o.RebindRunSession != nil {
				// The previous case finished its cleanup before we reached this
				// cell. Rebind here as a connection notification can arrive
				// while that case still owns an endpoint.
				err = o.RebindRunSession(deviceCtx, run, device)
				if err == nil {
					err = o.Net.ValidateSessionSelection(deviceCtx, run.WorkspaceID, network.sessionID, device)
				}
			}
			if err != nil {
				fail("network", err)
				return
			}
		}
		var test workersup.ManifestTest
		found := false
		for _, candidate := range definition.Manifest {
			if candidate.TestID == cell.TestID {
				test = candidate
				found = true
				break
			}
		}
		if !found {
			fail("assignment", errors.New("RUN_PLAN_TEST_ID_INVALID"))
			return
		}
		advance := o.runCase(deviceCtx, run, definition, test, d, hold, network, assignment)
		if err := o.finishRunCell(deviceCtx, run, cell.CellID, device); err != nil {
			fail("assignment", err)
			return
		}
		if !advance || deviceCtx.Err() != nil {
			return
		}
		if _, err := o.Authority.Device(deviceCtx, device); err != nil {
			return
		}
	}

}
