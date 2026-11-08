package authority

import (
	"context"
	"errors"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

// The caller owns the native lane until this function returns. HTTP cancellation
// ends the carrier, not the SDK operation or its asynchronous cleanup. Reads do
// not carry request IDs, so an idle status cannot acknowledge this particular
// request (which might not even have arrived yet). Stop seals the old session
// against late admission and stopped acknowledges its outstanding SDK cleanup.
func readOwnedNative[T any](ctx context.Context, a *Authority, workspace string, hold contracts.Hold, d contracts.Device, method string, read func(context.Context, contracts.Device) (T, error)) (T, error) {
	readOnce := func(ctx context.Context, device contracts.Device) (T, error) {
		owner := a.deviceLane(device.DeviceID)
		owner.state.Lock()
		stopVersion := owner.stopVersion
		owner.state.Unlock()
		callCtx, cancel := context.WithCancel(ctx)
		id := store.ID("native-read")
		call := a.registerCall(device.DeviceID, id, cancel)
		value, err := read(callCtx, device)
		callErr := callCtx.Err()
		callCause := context.Cause(callCtx)
		cancel()
		a.finishCall(device.DeviceID, id, call)
		if err == nil {
			return value, nil
		}
		var transport *providers.TransportError
		uncertain := callErr != nil
		if errors.As(err, &transport) {
			uncertain = transport.Written
		}
		if callErr != nil {
			err = errors.Join(callCause, callErr, err)
		}
		if !uncertain {
			return value, err
		}
		// A failed drain keeps this device closed to native work. Even teardown
		// input cannot bypass an unconfirmed read after its HTTP call ended.
		owner.readDrain = &device
		drainCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), a.settle)
		drainErr := a.drainNativeRead(drainCtx, workspace, hold, device, method, stopVersion, err)
		finish()
		if drainErr == nil {
			owner.readDrain = nil
		}
		// Do not reconnect/reissue this read against the sealed old session.
		// Preserve the original cancellation/timeout for observation classification.
		return value, &nativeReadInterrupted{cause: err, drain: drainErr}
	}
	value, err := readOnce(ctx, d)
	var interrupted *nativeReadInterrupted
	if err == nil || ctx.Err() != nil || errors.As(err, &interrupted) || providers.NativeReadFailureCode(err) != "NATIVE_OBSERVATION_TRANSPORT_FAILED" {
		return value, err
	}
	// Only a request proven not to have been written may use the existing
	// reconnect path. An unacknowledged SDK read must first seal its session.
	attached, reconnectErr := a.Reattach(ctx, workspace, d)
	if reconnectErr != nil {
		return value, &observationError{"OBSERVATION_CONNECTION_INTERRUPTED", reconnectErr}
	}
	return readOnce(ctx, attached)
}

// Classify by the original read failure. Cleanup diagnostics remain in Error
// and the closure/event, but a cleanup cancellation cannot replace the read's
// original OBSERVATION_TIMEOUT with OBSERVATION_CANCELLED.
type nativeReadInterrupted struct{ cause, drain error }

func (e *nativeReadInterrupted) Error() string { return errors.Join(e.cause, e.drain).Error() }
func (e *nativeReadInterrupted) Unwrap() error { return e.cause }

func (a *Authority) drainNativeRead(ctx context.Context, workspace string, hold contracts.Hold, expected contracts.Device, method string, stopVersion uint64, cause error) (result error) {
	started := time.Now()
	stoppedSession, resumed := false, false
	defer func() {
		// Cleanup timing belongs to the failed read, never to a successful retry.
		drainError := ""
		if result != nil {
			drainError = result.Error()
		}
		eventErr := a.Store.BatchEvents(ctx, nil, "observation.read_drained", hold.HoldID, map[string]any{
			"deviceId": expected.DeviceID, "sessionId": expected.SessionID, "method": method,
			"elapsedMs": time.Since(started).Milliseconds(), "error": cause.Error(), "drained": stoppedSession, "resumed": resumed,
			"drainError": drainError,
		}, []string{workspace})
		result = errors.Join(result, eventErr)
	}()
	owner := a.deviceLane(expected.DeviceID)
	owner.state.Lock()
	current, currentErr := a.Device(ctx, expected.DeviceID)
	resource, err := a.nativeSessionClosure(ctx, expected)
	if err != nil {
		owner.state.Unlock()
		return err
	}
	// A concurrent Stop may already have sealed this exact session, possibly
	// followed by Resume. Never regress that proof to closing after handoff.
	if resource.Status == "closed" && resource.ProofRef == "native-session-stopped:"+expected.SessionID {
		stoppedSession = true
		owner.state.Unlock()
		return nil
	}
	resource.OwnerScope, resource.OwnerID = hold.OwnerKind, hold.OwnerID
	resource.Critical, resource.RequiredForVerdict, resource.Status = true, true, "closing"
	resource.Reason = "native read carrier ended before session settlement"
	resource.Metadata = map[string]any{"sessionId": expected.SessionID, "method": method, "readError": cause.Error(), "startedAt": store.Now()}
	if err = a.Store.Put(ctx, "closure", resource.ResourceID, workspace, resource); err != nil {
		owner.state.Unlock()
		return err
	}
	if currentErr != nil || !sameRecoveryGeneration(expected, current) {
		owner.state.Unlock()
		return errors.Join(errors.New("NATIVE_SESSION_OWNER_CHANGED"), currentErr)
	}
	resume := !current.Fenced && owner.stopVersion == stopVersion
	current.Fenced = true
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: current.DeviceID, Value: current}}, "observation.read_draining", hold.HoldID, nil)
	if err == nil {
		current, err = a.beginStopLocked(ctx, workspace, current)
	}
	owner.state.Unlock()
	if err != nil {
		return err
	}
	stopped, err := a.finishStop(ctx, workspace, current)
	if err != nil {
		return err
	}
	stoppedSession = true
	if !sameRecoveryGeneration(expected, stopped) {
		// finishStop recorded the old session's proof before another owner
		// published a replacement. That replacement is not ours to reopen.
		return nil
	}
	owner.state.Lock()
	resume = resume && owner.stopVersion == stopVersion
	var opening *readSessionOpening
	if resume {
		opening = &readSessionOpening{from: stopped, done: make(chan struct{})}
		owner.readOpening = opening
	}
	owner.state.Unlock()
	if !resume {
		return nil
	}
	defer func() {
		owner.state.Lock()
		opening.err = result
		owner.readOpening = nil
		close(opening.done)
		owner.state.Unlock()
	}()
	p := a.providers[stopped.Platform]
	hello, err := p.OpenSession(ctx, stopped)
	if err != nil {
		return err
	}
	fresh, err := a.publishSessionForRead(ctx, workspace, stopped, hello, &stopVersion)
	if err != nil {
		return err
	}
	resumed = !fresh.Fenced
	if fresh.Fenced {
		// An explicit Stop arrived during reopen. Publish the new identity still
		// fenced and stop it too, so the control request retains ownership.
		_, err = a.finishStop(ctx, workspace, fresh)
	}
	return err
}
