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
func readOwnedNative[T any](ctx context.Context, a *Authority, workspace string, hold contracts.Hold, d contracts.Device, attemptID, method string, read func(context.Context, contracts.Device) (T, error)) (T, error) {
	if err := a.requireNativeSessionHandoffRead(ctx, workspace, d.DeviceID, attemptID, d.SessionID); err != nil {
		var zero T
		return zero, err
	}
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
		_, drainErr := a.drainNativeRead(drainCtx, workspace, hold, device, attemptID, method, stopVersion, err)
		finish()
		if drainErr == nil {
			owner.readDrain = nil
		}
		// The failed read is never replayed. Its replacement session and
		// attempt-scoped pending handoff are committed by drainNativeRead.
		return value, &nativeReadInterrupted{cause: err, drain: drainErr}
	}
	value, err := readOnce(ctx, d)
	if err == nil {
		err = a.confirmNativeSessionHandoffRead(ctx, workspace, d.DeviceID, attemptID)
	}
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
	value, err = readOnce(ctx, attached)
	if err == nil {
		err = a.confirmNativeSessionHandoffRead(ctx, workspace, attached.DeviceID, attemptID)
	}
	return value, err
}

// Classify by the original read failure. Cleanup diagnostics remain in Error
// and the closure/event, but a cleanup cancellation cannot replace the read's
// original OBSERVATION_TIMEOUT with OBSERVATION_CANCELLED.
type nativeReadInterrupted struct {
	cause, drain error
}

func (e *nativeReadInterrupted) Error() string { return errors.Join(e.cause, e.drain).Error() }
func (e *nativeReadInterrupted) Unwrap() error { return e.cause }

func (a *Authority) drainNativeRead(ctx context.Context, workspace string, hold contracts.Hold, expected contracts.Device, attemptID, method string, stopVersion uint64, cause error) (handoff *store.NativeSessionHandoff, result error) {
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
		return nil, err
	}
	// A concurrent Stop may already have sealed this exact session, possibly
	// followed by Resume. Never regress that proof to closing after handoff.
	if nativeSessionClosed(resource, expected.DeviceID, expected.SessionID) {
		stoppedSession = true
		owner.state.Unlock()
		return nil, nil
	}
	resource.OwnerScope, resource.OwnerID = hold.OwnerKind, hold.OwnerID
	resource.Critical, resource.RequiredForVerdict, resource.Status = true, true, "closing"
	resource.Reason = "native read carrier ended before session settlement"
	resource.Metadata = map[string]any{"sessionId": expected.SessionID, "method": method, "readError": cause.Error(), "startedAt": store.Now()}
	if err = a.Store.Put(ctx, "closure", resource.ResourceID, workspace, resource); err != nil {
		owner.state.Unlock()
		return nil, err
	}
	if currentErr != nil || !sameRecoveryGeneration(expected, current) {
		owner.state.Unlock()
		return nil, errors.Join(errors.New("NATIVE_SESSION_OWNER_CHANGED"), currentErr)
	}
	resume := !current.Fenced && owner.stopVersion == stopVersion
	current.Fenced = true
	err = a.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: current.DeviceID, Value: current}}, "observation.read_draining", hold.HoldID, nil)
	if err == nil {
		current, err = a.beginStopLocked(ctx, workspace, current)
	}
	owner.state.Unlock()
	if err != nil {
		return nil, err
	}
	stopped, err := a.finishStop(ctx, workspace, current)
	if err != nil {
		return nil, err
	}
	stoppedSession = true
	if !sameRecoveryGeneration(expected, stopped) {
		// finishStop recorded the old session's proof before another owner
		// published a replacement. That replacement is not ours to reopen.
		return nil, nil
	}
	if attemptID != "" {
		// A replacement corresponds to at most one immutable handoff intent.
		// If its first read is uncertain too, opening another session would
		// collide with that intent after the new process already exists. The
		// current replacement is now closed; retain the pending intent and fail
		// closed so the attempt cannot silently skip the unconfirmed frontier.
		if _, _, pendingErr := a.Store.NativeSessionHandoffIntent(ctx, workspace, stopped.DeviceID, attemptID); pendingErr == nil {
			return nil, errors.New("NATIVE_SESSION_HANDOFF_READ_UNCONFIRMED")
		} else if !errors.Is(pendingErr, store.ErrNotFound) {
			return nil, pendingErr
		}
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
		return nil, nil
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
		return nil, err
	}
	fresh, confirmedHandoff, err := a.publishSessionForRead(ctx, workspace, stopped, hello, attemptID, &stopVersion)
	if err != nil {
		return nil, err
	}
	resumed = !fresh.Fenced
	if fresh.Fenced {
		// An explicit Stop arrived during reopen. Publish the new identity still
		// fenced and stop it too, so the control request retains ownership.
		_, err = a.finishStop(ctx, workspace, fresh)
		confirmedHandoff = nil
	}
	if err == nil {
		handoff = confirmedHandoff
	}
	return handoff, err
}
