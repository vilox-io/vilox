package authority

import (
	"context"
	"errors"
	"reflect"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

var ErrExecutorRestartRequired = providers.ErrNativeExecutorRestartRequired

var errNativeSessionDrainUnconfirmed = errors.New("NATIVE_SESSION_DRAIN_UNCONFIRMED")

func sameRecoveryGeneration(a, b contracts.Device) bool {
	return a.DeviceID == b.DeviceID && a.PlatformIdentityRef == b.PlatformIdentityRef &&
		a.Platform == b.Platform && a.PreparationID == b.PreparationID &&
		a.SessionID == b.SessionID && a.HoldID == b.HoldID
}

func (a *Authority) Stop(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
	owner := a.deviceLane(expected.DeviceID)
	lane := a.lane(expected.DeviceID)
	lane.Lock()
	opening := owner.readOpening
	if opening != nil && !sameRecoveryGeneration(expected, opening.from) {
		opening = nil
	}
	current, err := a.Device(ctx, expected.DeviceID)
	// A Stop captured before a read's automatic session handoff still owns
	// that exact handoff. It must not disappear merely because reopen won.
	if err == nil && opening != nil && opening.to != "" && current.SessionID == opening.to {
		expected.SessionID = opening.to
	}
	if err == nil && !sameRecoveryGeneration(expected, current) {
		err = errors.New("NATIVE_SESSION_OWNER_CHANGED")
	}
	if err == nil && current.HoldID != "" {
		_, err = a.Hold(ctx, current.HoldID, workspace)
	}
	if err == nil {
		if current.PreparationID != "" {
			a.mu.Lock()
			call := a.preparations[current.PreparationID]
			a.mu.Unlock()
			if call != nil && call.closing {
				err = errors.New("PREPARATION_CLOSURE_IN_PROGRESS")
			}
		}
	}
	if err == nil {
		owner.stopVersion++
		current, err = a.beginStopLocked(ctx, workspace, current)
	}
	if err == nil {
		owner.stopsInFlight++
		defer func() {
			lane.Lock()
			owner.stopsInFlight--
			lane.Unlock()
		}()
	}
	lane.Unlock()
	if err != nil {
		return current, err
	}
	stopped, stopErr := a.finishStop(ctx, workspace, current)
	if opening == nil {
		return stopped, stopErr
	}
	// Stop already reached the control channel. If reopen was in flight, its
	// new identity must also settle before this Stop can acknowledge closure.
	select {
	case <-ctx.Done():
		return stopped, errors.Join(stopErr, ctx.Err())
	case <-opening.done:
	}
	if opening.err != nil {
		return stopped, errors.Join(stopErr, opening.err)
	}
	lane.Lock()
	current, err = a.Device(ctx, expected.DeviceID)
	if err == nil && opening.to != "" && current.SessionID == opening.to {
		expected = opening.from
		expected.SessionID = opening.to
		if sameRecoveryGeneration(expected, current) {
			current, err = a.beginStopLocked(ctx, workspace, current)
		} else {
			err = errors.New("NATIVE_SESSION_OWNER_CHANGED")
		}
	} else if err == nil {
		err = errors.New("NATIVE_SESSION_OWNER_CHANGED")
	}
	lane.Unlock()
	if err != nil {
		return current, errors.Join(stopErr, err)
	}
	return a.finishStop(ctx, workspace, current)
}

// Admission closes before native I/O. Status and stop use the control channel,
// so a blocked SDK call cannot keep this request behind the UI task it stops.
func (a *Authority) beginStopLocked(ctx context.Context, workspace string, d contracts.Device) (contracts.Device, error) {
	// A manual owner may exist before native preparation. There is no native
	// producer to fence or stop in that state; changing Fenced here would make
	// the hold impossible to release and strand an otherwise unprepared device.
	if d.SessionID == "" && d.PreparationID == "" && d.ActiveInputID == "" {
		return d, nil
	}
	d.Fenced = true
	docs, err := a.interruptPreparation(ctx, d)
	if err != nil {
		return d, err
	}
	if d.SessionID != "" {
		closing, err := a.nativeSessionClosure(ctx, d)
		if err != nil {
			return d, err
		}
		// Repeated Stop still controls the same executor, but cannot revoke
		// the durable closure proof already recorded for this exact session.
		if closing.Status != "closed" || closing.ProofRef == "" {
			closing.Status, closing.ProofRef = "closing", ""
		}
		docs = append(docs, store.Doc{Kind: "closure", ID: closing.ResourceID, Workspace: workspace, Value: closing})
	}
	docs = append(docs, store.Doc{Kind: "device", ID: d.DeviceID, Value: d})
	if err := a.Store.Batch(ctx, docs, "device.execution_stopping", d.DeviceID, nil); err != nil {
		return d, err
	}
	a.cancelLifecycleCalls(d.DeviceID)
	return d, nil
}

func (a *Authority) finishStop(ctx context.Context, workspace string, d contracts.Device) (contracts.Device, error) {
	// An abandoned SDK call may keep reporting stopping indefinitely. The
	// transport caps each status request, not the drain. Give standalone
	// cleanup the existing lifecycle budget so it cannot hold the device's
	// completion gate forever. A run with a deadline keeps its own budget.
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.lifecycleSettle)
		defer cancel()
	}
	if err := a.stopNativeLifecycleSources(ctx, workspace, d); err != nil {
		return d, err
	}
	p := a.providers[d.Platform]
	if p == nil {
		return d, errors.New("PROVIDER_UNAVAILABLE")
	}
	if d.SessionID == "" {
		return d, a.closeLiveCalls(ctx, d.DeviceID)
	}
	if source, closed, err := a.closedExecutorSource(ctx, d); err != nil {
		return d, err
	} else if closed {
		// The original endpoint is gone. Its fully closed producer chain is
		// terminal evidence; asking that endpoint to acknowledge Stop cannot work.
		if err := a.closeLiveCalls(ctx, d.DeviceID); err != nil {
			return d, err
		}
		if err := a.recordSessionSourceClosed(ctx, workspace, d, source); err != nil {
			return d, err
		}
		return a.Device(ctx, d.DeviceID)
	}
	result, err := p.StopSession(ctx, d)
	if err != nil {
		var transport *providers.TransportError
		var protocol *providers.ProtocolError
		if (errors.As(err, &transport) || errors.Is(err, providers.ErrNativeBindingUnavailable)) && !errors.As(err, &protocol) {
			retired, retirementErr := a.retireChangedKernelBoot(ctx, workspace, d)
			if retirementErr != nil {
				return d, errors.Join(err, retirementErr)
			}
			if retired {
				return a.Device(ctx, d.DeviceID)
			}
		}
		// Only the read/control carrier is reattached. No SDK input is resent.
		attached, reconnectErr := a.Reattach(ctx, workspace, d)
		if reconnectErr != nil {
			return d, errors.Join(err, reconnectErr)
		}
		d = attached
		status, readErr := p.SessionStatus(ctx, d)
		if readErr != nil {
			return d, errors.Join(err, readErr)
		}
		if status.SessionID != d.SessionID {
			return d, providers.ErrNativeControlIdentityChanged
		}
		switch status.State {
		case "idle", "running":
			// The first stop did not arrive. Stopping this exact session is a
			// control operation; it never repeats its SDK task.
			result, err = p.StopSession(ctx, d)
			if err != nil {
				return d, err
			}
		case "stopping", "stopped", "restart_required":
			result = contracts.NativeSessionStopResult{SessionID: status.SessionID, State: status.State}
		default:
			return d, errors.New("NATIVE_SESSION_STATUS_INVALID")
		}
	}
	if result.SessionID != d.SessionID {
		return d, providers.ErrNativeControlIdentityChanged
	}
	for result.State == "stopping" {
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return d, errors.Join(errNativeSessionDrainUnconfirmed, ctx.Err())
		case <-timer.C:
		}
		status, err := p.SessionStatus(ctx, d)
		if err != nil {
			if ctx.Err() != nil {
				return d, errors.Join(errNativeSessionDrainUnconfirmed, ctx.Err(), err)
			}
			return d, err
		}
		if status.SessionID != d.SessionID {
			return d, providers.ErrNativeControlIdentityChanged
		}
		result.State = status.State
	}
	// Losing the carrier cannot prove that the executor must be replaced.
	// Only an explicit result from this session authorizes that transition.
	switch result.State {
	case "restart_required":
		return d, ErrExecutorRestartRequired
	case "stopped":
	default:
		return d, errors.New("NATIVE_SESSION_STOP_UNCONFIRMED")
	}
	if err := a.closeLiveCalls(ctx, d.DeviceID); err != nil {
		return d, err
	}
	if err := a.recordSessionClosed(ctx, workspace, d); err != nil {
		return d, err
	}
	return a.Device(ctx, d.DeviceID)
}

func sessionResourceID(device, session string) string {
	return "execution-session:" + device + ":" + session
}

// Both a matching native Stop and verified closure of its producer chain end
// this exact session. Consumers use that terminal fact, not its proof wording.
func nativeSessionClosed(resource contracts.ResourceClosure, device, session string) bool {
	return resource.ResourceID == sessionResourceID(device, session) && resource.Kind == "native_session" &&
		resource.DeviceID == device && resource.Status == "closed" && resource.ProofRef != ""
}

func (a *Authority) nativeSessionClosure(ctx context.Context, d contracts.Device) (contracts.ResourceClosure, error) {
	resource := contracts.ResourceClosure{ResourceID: sessionResourceID(d.DeviceID, d.SessionID), Kind: "native_session", OwnerScope: "device", OwnerID: d.DeviceID, DeviceID: d.DeviceID}
	_, err := a.Store.Get(ctx, "closure", resource.ResourceID, &resource)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return resource, err
}

// Closing a session releases its input lane, not the business outcome of an
// interrupted command. Historical steps and attempts remain interrupted.
func (a *Authority) recordSessionClosed(ctx context.Context, workspace string, expected contracts.Device) error {
	return a.recordSessionEnded(ctx, workspace, expected, "native-session-stopped:"+expected.SessionID, "NATIVE_SESSION_STOPPED")
}

func (a *Authority) recordSessionSourceClosed(ctx context.Context, workspace string, expected contracts.Device, source contracts.PreparationRecord) error {
	return a.recordSessionEnded(ctx, workspace, expected, "native-session-source-closed:"+source.PreparationID+":"+expected.SessionID, "NATIVE_EXECUTOR_SOURCE_CLOSED")
}

func (a *Authority) recordSessionEnded(ctx context.Context, workspace string, expected contracts.Device, proof, code string) error {
	lane := a.lane(expected.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	d, err := a.Device(ctx, expected.DeviceID)
	if err != nil {
		return err
	}
	if !sameRecoveryGeneration(expected, d) {
		return errors.New("NATIVE_SESSION_OWNER_CHANGED")
	}
	rows, err := a.Store.SessionInputs(ctx, workspace, d.DeviceID, d.SessionID)
	if err != nil {
		return err
	}
	docs := []store.Doc{}
	externalUnresolved := false
	if d.ActiveInputID != "" {
		var active contracts.NativeInput
		if _, err := a.Store.GetInWorkspace(ctx, "input", d.ActiveInputID, workspace, &active); err != nil {
			return err
		}
		externalUnresolved = sdkUnresolved(active) && !a.sdkReleaseResolved(ctx, active)
	}
	for _, raw := range rows {
		var input contracts.NativeInput
		if err := contracts.DecodeJSON(raw, &input); err != nil {
			return err
		}
		if input.DeviceID == d.DeviceID && input.SessionID == d.SessionID && pending(input) && input.CertaintyMode == "native_rpc" {
			input.Settlement, input.ErrorCode, input.FinishedAt = "interrupted", code, store.Now()
			docs = append(docs, store.Doc{Kind: "input", ID: input.InputID, Workspace: workspace, Value: input})
		}
		if sdkUnresolved(input) && !a.sdkReleaseResolved(ctx, input) {
			externalUnresolved = true
		}
	}
	if !externalUnresolved {
		d.ActiveInputID = ""
	}
	resource, err := a.nativeSessionClosure(ctx, d)
	if err != nil {
		return err
	}
	resource.Status, resource.ProofRef = "closed", proof
	docs = append(docs, store.Doc{Kind: "closure", ID: resource.ResourceID, Workspace: workspace, Value: resource}, store.Doc{Kind: "device", ID: d.DeviceID, Value: d})
	if err := a.Store.Batch(ctx, docs, "device.session_stopped", d.DeviceID, map[string]any{"sessionId": d.SessionID}); err != nil {
		return err
	}
	if externalUnresolved {
		return errors.New("APP_SDK_UNCONFIRMED")
	}
	return nil
}

func (a *Authority) releaseResolved(ctx context.Context, input contracts.NativeInput) bool {
	if input.CertaintyMode == "app_sdk" {
		return !sdkUnresolved(input) || a.sdkReleaseResolved(ctx, input)
	}
	if input.Settlement == "interrupted" && a.actReleaseResolved(ctx, input) {
		return true
	}
	if input.CertaintyMode == "verified_tool_receipt" {
		return !pending(input) && input.Settlement != "interrupted" || a.lifecycleReleaseResolved(ctx, input) || a.webReleaseResolved(ctx, input)
	}
	if input.Settlement != "interrupted" {
		return !pending(input)
	}
	if a.terminateReleaseResolved(ctx, input) {
		return true
	}
	var closed contracts.ResourceClosure
	_, err := a.Store.Get(ctx, "closure", sessionResourceID(input.DeviceID, input.SessionID), &closed)
	return err == nil && nativeSessionClosed(closed, input.DeviceID, input.SessionID)
}

// ResetExecution is the execution-lane boundary for an interrupted attempt.
// Its caller prepares fixtures and creates a new attempt after this returns.
// It never reruns a command or treats the previous attempt as successful.
func (a *Authority) DrainExecution(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
	stopped, err := a.Stop(ctx, workspace, expected)
	if errors.Is(err, ErrExecutorRestartRequired) {
		return a.retireExecutorSource(ctx, workspace, stopped)
	}
	if err != nil {
		var transport *providers.TransportError
		var protocol *providers.ProtocolError
		drainExpired := errors.Is(err, errNativeSessionDrainUnconfirmed) && errors.Is(err, context.DeadlineExceeded)
		if ctx.Err() == nil && (drainExpired || errors.As(err, &transport) || errors.Is(err, providers.ErrNativeBindingUnavailable)) && !errors.As(err, &protocol) {
			// The original session did not acknowledge a completed Stop. Reset
			// can still retire its verified producer chain. That proof ends the
			// lane, without settling the abandoned operation's business effect.
			retired, closeErr := a.retireExecutorSource(ctx, workspace, stopped)
			if closeErr != nil {
				return retired, errors.Join(err, closeErr)
			}
			return retired, nil
		}
		return stopped, err
	}
	return stopped, nil
}

func (a *Authority) ResumeExecution(ctx context.Context, workspace string, stopped contracts.Device) (contracts.Device, error) {
	// Reopening replaces the UI executor. Serialize the entire identity handoff
	// with a cancelled read's automatic reopen, which already owns this lane.
	// Stop remains on its independent control channel throughout either path.
	leave, err := a.nativeTurn(ctx, stopped.DeviceID)
	if err != nil {
		return stopped, err
	}
	defer leave()
	return a.resumeExecution(ctx, workspace, stopped)
}

// The caller owns the native lane across the complete identity handoff.
func (a *Authority) resumeExecution(ctx context.Context, workspace string, stopped contracts.Device) (contracts.Device, error) {
	if _, closed, err := a.closedExecutorSource(ctx, stopped); err != nil {
		return stopped, err
	} else if closed {
		stopped, err = a.restartExecutor(ctx, workspace, stopped)
		if err != nil {
			return stopped, err
		}
	}
	p := a.providers[stopped.Platform]
	status, err := p.SessionStatus(ctx, stopped)
	if err != nil {
		return stopped, err
	}
	var hello contracts.NativeHello
	if status.State == "stopped" {
		hello, err = p.OpenSession(ctx, stopped)
		if err != nil {
			return stopped, err
		}
	} else if status.State == "idle" && stopped.Fenced && stopped.ActiveInputID == "" {
		// An owned executor was replaced while host admission remained closed.
		hello = contracts.NativeHello{ProtocolVersion: contracts.NativeProtocolVersion, DeviceID: stopped.DeviceID, Platform: stopped.Platform, BootIdentity: stopped.BootIdentity, Session: status, Capabilities: stopped.Capabilities}
	} else {
		return stopped, errors.New("NATIVE_SESSION_NOT_DRAINED")
	}
	return a.publishSession(ctx, workspace, stopped, hello)
}

func (a *Authority) ResetExecution(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
	if expected.PreparationID == "" || expected.SessionID == "" {
		return expected, errors.New("NATIVE_TRANSPORT_NOT_PREPARED")
	}
	stopped, err := a.DrainExecution(ctx, workspace, expected)
	if err != nil {
		return stopped, err
	}
	return a.ResumeExecution(ctx, workspace, stopped)
}

func (a *Authority) publishSession(ctx context.Context, workspace string, expected contracts.Device, hello contracts.NativeHello) (contracts.Device, error) {
	d, _, err := a.publishSessionForRead(ctx, workspace, expected, hello, "", nil)
	return d, err
}

func (a *Authority) publishSessionForRead(ctx context.Context, workspace string, expected contracts.Device, hello contracts.NativeHello, attemptID string, readStopVersion *uint64) (contracts.Device, *store.NativeSessionHandoff, error) {
	lane := a.lane(expected.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	d, err := a.Device(ctx, expected.DeviceID)
	if err != nil {
		return d, nil, err
	}
	if !sameRecoveryGeneration(expected, d) || !d.Fenced || providers.ValidateHello(hello, d) != nil || hello.Session.State != "idle" {
		return d, nil, errors.New("NATIVE_SESSION_REPLACEMENT_INVALID")
	}
	if unresolved, err := a.sdkSessionUnresolved(ctx, workspace, d); err != nil || unresolved {
		return d, nil, errors.Join(errors.New("APP_SDK_UNCONFIRMED"), err)
	}
	// The shared connection retains its setup owner when another workspace
	// resumes it. Validate the old binding before publishing the new session.
	preparation, err := a.completedPreparationBinding(ctx, d)
	if err != nil {
		return d, nil, err
	}
	oldSessionID := d.SessionID
	var handoff *store.NativeSessionHandoff
	if readStopVersion != nil && attemptID != "" {
		var attempt contracts.Attempt
		if _, err = a.Store.GetInWorkspace(ctx, "attempt", attemptID, workspace, &attempt); err != nil {
			return d, nil, err
		}
		var closure contracts.ResourceClosure
		if _, err = a.Store.GetInWorkspace(ctx, "closure", sessionResourceID(d.DeviceID, oldSessionID), workspace, &closure); err != nil {
			return d, nil, err
		}
		if attempt.AttemptID != attemptID || attempt.RunID == "" || attempt.DeviceID != d.DeviceID ||
			attempt.HoldID != d.HoldID || attempt.EpochAtStart != d.Epoch ||
			attempt.SessionIDAtStart == "" || attempt.SealedAt != "" || attempt.Lifecycle != "running" ||
			!nativeSessionClosed(closure, d.DeviceID, oldSessionID) ||
			closure.OwnerScope != "run" || closure.OwnerID != attempt.RunID ||
			closure.ProofRef == "" {
			return d, nil, errors.New("NATIVE_SESSION_HANDOFF_CLOSURE_UNCONFIRMED")
		}
		handoff = &store.NativeSessionHandoff{
			Contract: store.NativeSessionHandoffContract, WorkspaceID: workspace,
			DeviceID: d.DeviceID, RunID: attempt.RunID, AttemptID: attemptID,
			HoldID: d.HoldID, PreparationID: d.PreparationID, Epoch: d.Epoch,
			OldSessionID: oldSessionID, NewSessionID: hello.Session.SessionID,
			OldClosureID: closure.ResourceID, OldClosureProof: closure.ProofRef,
			OldClosureOwner: closure.OwnerScope, OldClosureOwnerID: closure.OwnerID, CreatedAt: store.Now(),
		}
	}
	d.SessionID, d.NativeSequence, d.ActiveInputID, d.Fenced = hello.Session.SessionID, 0, "", false
	if readStopVersion != nil {
		owner := a.deviceLane(d.DeviceID)
		d.Fenced = owner.stopVersion != *readStopVersion
	}
	d.Capabilities = providers.RuntimeCapabilities(d.Platform, hello.Capabilities)
	d.Control = readyControl(d, "fresh native execution session")
	preparation.CandidateDevice = d
	preparation.BindingProof["sessionId"] = d.SessionID
	docs := []store.Doc{{Kind: "device", ID: d.DeviceID, Value: d}, {Kind: "preparation", ID: d.PreparationID, Workspace: preparation.WorkspaceID, Value: preparation}}
	if d.HoldID != "" {
		hold, err := a.Hold(ctx, d.HoldID, workspace)
		if err != nil {
			return d, nil, err
		}
		hold.SessionID = d.SessionID
		docs = append(docs, store.Doc{Kind: "hold", ID: hold.HoldID, Workspace: workspace, Value: hold})
	}
	if handoff != nil {
		docs = append(docs, store.Doc{
			Kind: "native_session_handoff_intent", ID: store.NativeSessionHandoffIntentID(d.DeviceID, attemptID),
			Workspace: workspace, Value: *handoff, CreateOnly: true,
		})
	}
	err = a.Store.BatchEvents(ctx, docs, "device.session_opened", d.DeviceID, map[string]any{"sessionId": d.SessionID}, []string{workspace, preparation.WorkspaceID})
	if err == nil && readStopVersion != nil {
		if opening := a.deviceLane(d.DeviceID).readOpening; opening != nil && sameRecoveryGeneration(expected, opening.from) {
			opening.to = d.SessionID
		}
	}
	if err != nil {
		return d, nil, err
	}
	return d, handoff, nil
}

func (a *Authority) retireExecutorSource(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
	// The platform adapter closes only this preparation's executor/test process.
	// It does not reboot the operating system or clear App data.
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.lifecycleSettle)
		defer cancel()
	}
	lane := a.lane(expected.DeviceID)
	if err := lane.LockContext(ctx); err != nil {
		return expected, err
	}
	record, err := func() (contracts.PreparationRecord, error) {
		var record contracts.PreparationRecord
		current, err := a.Device(ctx, expected.DeviceID)
		if err != nil {
			return record, err
		}
		if !sameRecoveryGeneration(expected, current) || !current.Fenced {
			return record, errors.New("NATIVE_SESSION_OWNER_CHANGED")
		}
		if current.HoldID != "" {
			if _, err := a.Hold(ctx, current.HoldID, workspace); err != nil {
				return record, err
			}
		}
		if _, err := a.Store.Get(ctx, "preparation", current.PreparationID, &record); err != nil {
			return record, err
		}
		candidate := record.CandidateDevice
		if unadmittedExecutor(record, current) {
			candidate = record.BaseDevice
		}
		if record.PreparationID != current.PreparationID || record.DeviceID != current.DeviceID || candidate.PreparationID != record.PreparationID || !sameNativeBindingIdentity(candidate, current) {
			return record, errors.New("NATIVE_PREPARATION_CHANGED")
		}
		return record, nil
	}()
	lane.Unlock()
	if err != nil {
		return expected, err
	}
	owner := preparationClosure{holdID: expected.HoldID, retainBinding: true}
	if _, err := a.closePreparation(ctx, record.WorkspaceID, record.PreparationID, owner, map[string]bool{}, nil); err != nil {
		return expected, err
	}
	if err := a.closeLiveCalls(ctx, expected.DeviceID); err != nil {
		return expected, err
	}
	closed, verified, err := a.closedExecutorSource(ctx, expected)
	if err != nil {
		return expected, err
	}
	if !verified {
		return expected, errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
	}
	if err := a.recordSessionSourceClosed(ctx, workspace, expected, closed); err != nil {
		return expected, err
	}
	return a.Device(ctx, expected.DeviceID)
}

func (a *Authority) restartExecutor(ctx context.Context, workspace string, expected contracts.Device) (contracts.Device, error) {
	stopped, err := a.retireExecutorSource(ctx, workspace, expected)
	if err != nil {
		return stopped, err
	}
	var record contracts.PreparationRecord
	if _, err := a.Store.Get(ctx, "preparation", stopped.PreparationID, &record); err != nil {
		return stopped, err
	}
	expected = stopped
	prep := providers.Preparation{WorkspaceID: workspace, Artifact: providers.Parameter(record, "artifact"), TestArtifact: providers.Parameter(record, "testArtifact"), TeamID: providers.Parameter(record, "teamId")}
	if plan, ok := ctx.Value(captureSourceControllerPlanKey{}).(*contracts.PreparationRecord); ok {
		prep.Artifact, prep.TestArtifact, prep.TeamID = providers.Parameter(*plan, "artifact"), providers.Parameter(*plan, "testArtifact"), providers.Parameter(*plan, "teamId")
	}
	fresh, err := a.runPreparation(ctx, expected.DeviceID, prep, "executor", nil, true, &expected)
	if err != nil {
		return fresh.CandidateDevice, err
	}
	lane := a.lane(expected.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	d, err := a.Device(ctx, expected.DeviceID)
	if err != nil {
		return d, err
	}
	if d.PreparationID != fresh.PreparationID || d.HoldID != expected.HoldID || d.SessionID == expected.SessionID || d.SessionID == "" {
		return d, errors.New("NATIVE_EXECUTOR_REPLACEMENT_INVALID")
	}
	d.ActiveInputID = ""
	return d, a.Store.Put(ctx, "device", d.DeviceID, "", d)
}

// This is a proof about the exact executor's producers, not about the outcome
// of its last command. All original input results remain interrupted/unknown.
func (a *Authority) closedExecutorSource(ctx context.Context, d contracts.Device) (contracts.PreparationRecord, bool, error) {
	var r contracts.PreparationRecord
	if d.PreparationID == "" {
		return r, false, nil
	}
	if _, err := a.Store.Get(ctx, "preparation", d.PreparationID, &r); err != nil {
		return r, false, err
	}
	if r.State != "resources_closed" {
		return r, false, nil
	}
	candidate := r.CandidateDevice
	if unadmittedExecutor(r, d) {
		// The replacement never owned a native session. Keep requiring the
		// inherited session's independent retirement receipt.
		session, err := a.nativeSessionClosure(ctx, d)
		if err != nil || !nativeSessionClosed(session, d.DeviceID, d.SessionID) {
			return r, false, errors.Join(err, errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED"))
		}
		candidate = r.BaseDevice
	}
	if !d.Fenced || r.PreparationID != d.PreparationID || r.DeviceID != d.DeviceID || candidate.PreparationID != r.PreparationID || !sameNativeBindingIdentity(candidate, d) {
		return r, false, errors.New("NATIVE_PREPARATION_CHANGED")
	}
	for _, resource := range r.Resources {
		if resource.OwnerID != r.PreparationID || resource.DeviceID != d.DeviceID || resource.Status != "closed" || resource.ProofRef == "" {
			return r, false, errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
		}
	}
	return r, true, nil
}

// RetiredExecutorSource reads the original holder's closed producer chain. It
// permits finalization to keep the admission fence without starting another
// executor; it proves neither business App retirement nor command success.
func (a *Authority) RetiredExecutorSource(ctx context.Context, workspace, run string, expected contracts.Hold, d contracts.Device) (bool, error) {
	lane := a.lane(d.DeviceID)
	lane.Lock()
	defer lane.Unlock()
	current, err := a.Device(ctx, d.DeviceID)
	if err != nil {
		return false, err
	}
	hold, err := a.Hold(ctx, expected.HoldID, workspace)
	if err != nil {
		return false, err
	}
	if !sameRecoveryGeneration(current, d) || !sameNativeBindingIdentity(current, d) || current.ConnectionGeneration != d.ConnectionGeneration || current.BootIdentity != d.BootIdentity || current.Epoch != d.Epoch ||
		hold.HoldID != expected.HoldID || hold.WorkspaceID != workspace || hold.WorkspaceID != expected.WorkspaceID || hold.OwnerKind != "run" || hold.OwnerKind != expected.OwnerKind || hold.OwnerID != run || hold.OwnerID != expected.OwnerID || hold.DeviceID != d.DeviceID || hold.DeviceID != expected.DeviceID || hold.HoldID != d.HoldID ||
		hold.Epoch != expected.Epoch || hold.Epoch != d.Epoch || hold.SessionID != expected.SessionID || hold.PrincipalID != expected.PrincipalID || (hold.State != "active" && hold.State != "needs_attention" && hold.State != "offline_hold") {
		return false, errors.New("NATIVE_EXECUTOR_SOURCE_OWNER_CHANGED")
	}
	if current.SessionID != hold.SessionID {
		if err := a.closedRunExecutorReplacement(ctx, current, hold); err != nil {
			return false, err
		}
	}
	source, retired, err := a.closedExecutorSource(ctx, current)
	if err != nil || !retired {
		return false, err
	}
	if source.WorkspaceID != workspace {
		return false, errors.New("NATIVE_EXECUTOR_SOURCE_OWNER_CHANGED")
	}
	for _, resource := range source.Resources {
		var original contracts.ResourceClosure
		if _, err := a.Store.GetInWorkspace(ctx, "closure", resource.ResourceID, workspace, &original); err != nil {
			return false, err
		}
		if !reflect.DeepEqual(original, resource) {
			return false, errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
		}
	}
	var session contracts.ResourceClosure
	if _, err := a.Store.GetInWorkspace(ctx, "closure", sessionResourceID(current.DeviceID, current.SessionID), workspace, &session); err != nil {
		return false, err
	}
	// Session closure belongs either to the device or to the current holder
	// when an interrupted read drained under that holder's ownership.
	ownerMatches := session.OwnerScope == "device" && session.OwnerID == current.DeviceID ||
		session.OwnerScope == hold.OwnerKind && session.OwnerID == hold.OwnerID
	if !nativeSessionClosed(session, current.DeviceID, current.SessionID) || !ownerMatches {
		return false, errors.New("NATIVE_EXECUTOR_SOURCE_CLOSURE_UNCONFIRMED")
	}
	return true, nil
}
