package providers

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"syscall"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/occupy"
)

// RunnerDeathRepreparer rebuilds one device's native runner after the
// transport proves the existing one is gone. The authority owns the actual
// preparation; the registry only knows how to ask. The returned device carries
// the new session identity the caller must retry against, because the device
// snapshot the caller holds is stale the moment the runner is rebuilt.
type RunnerDeathRepreparer func(ctx context.Context, deviceID string) (contracts.Device, error)

// SetRepreparer wires runner-death recovery after construction. The registry
// is created before the authority that owns preparation, so this dependency
// is injected rather than imported; nil keeps recovery disabled exactly as
// before.
func (r *AgentRegistry) SetRepreparer(reprepare RunnerDeathRepreparer) {
	r.mu.Lock()
	r.reprepare = reprepare
	r.mu.Unlock()
}

func (r *AgentRegistry) repreparer() RunnerDeathRepreparer {
	r.mu.RLock()
	reprepare := r.reprepare
	r.mu.RUnlock()
	return reprepare
}

// ErrRunnerRecoveredInputSkipped is the sentinel a device-operation owner
// returns after it rebuilt a dead runner instead of executing the caller's
// input. The input provably never reached the runner (no byte was written),
// the rebuilt session is live, and the caller decides what to do next —
// nothing is replayed. It is not a failure of the operation's intent; it is
// the honest report that the operation did not happen.
var ErrRunnerRecoveredInputSkipped = errors.New("DEVICE_RUNNER_RECOVERED_INPUT_SKIPPED")

// Rebuild only for a refused listener or a broken established session.
// Resolving a tunnel and waiting for the network can fail with a live runner.
func runnerDeathFingerprint(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var dial *CarrierDialError
	if errors.As(err, &dial) {
		var refused *USBMuxRefusedError
		return errors.Is(dial, syscall.ECONNREFUSED) || errors.As(dial, &refused)
	}
	var session *SessionBrokenError
	return errors.As(err, &session)
}

// RunnerDeathTransport exposes the fingerprint check to the orchestrator's
// run-boundary probe. The probe and the in-call recovery must agree exactly
// on what counts as a dead runner, or the batch would rebuild on failures
// the registry correctly treats as a live runner answering.
func RunnerDeathTransport(err error) bool {
	return runnerDeathFingerprint(err)
}

// runnerDeathForDevice extends the transport fingerprint with the one registry
// fact that is not transport-shaped: a call dispatched with a live session
// identity that finds no binding anymore. The binding disappears only when the
// launcher exit closed it — a device that was never prepared carries no
// session identity into a native call in the first place.
func runnerDeathForDevice(d contracts.Device, err error) bool {
	if runnerDeathFingerprint(err) {
		return true
	}
	return d.SessionID != "" && errors.Is(err, ErrNativeBindingUnavailable)
}

// SupportsRunnerRecovery is the shared boundary for runner-death recovery.
// iOS runners on both physical devices and simulators can die mid-preparation
// in ways the authority can rebuild — process termination, a broken XCTest
// daemon channel, or external test-lifecycle teardown. The recovery invariant
// is platform-independent: an in-flight operation's effect is unknown after
// the runner dies, the ended cell keeps its original failure, and only cells
// that have not started may use the rebuilt session. Android's instrumentation
// is the same shape: its listener can die while the process lingers, and the
// preparation's install step is idempotent, so the same rebuild applies.
// Harmony keeps its original transport failure rather than an unsupported
// recovery error.
func SupportsRunnerRecovery(d contracts.Device) bool {
	return d.Platform == "ios" || d.Platform == "android"
}

var errRunnerRecoveryPanicked = errors.New("runner recovery panicked")

type runnerRecoveryPhase uint8

const (
	runnerRecoveryRunning runnerRecoveryPhase = iota
	runnerRecoveryAwaitingLeader
	runnerRecoveryCompleted
)

type runnerRecoveryFlight struct {
	signal              chan struct{}
	cleared             chan struct{}
	phase               runnerRecoveryPhase
	device              contracts.Device
	err                 error
	allowLeaderTakeover bool
	waiters             int
}

type runnerRecoveryState struct {
	registry *AgentRegistry
	deviceID string
	mu       sync.Mutex
	flight   *runnerRecoveryFlight
}

type runnerRecoveryRole uint8

const (
	runnerRecoveryLeader runnerRecoveryRole = iota
	runnerRecoveryWaiter
	runnerRecoveryWaitClear
)

func (r *AgentRegistry) recoveryState(deviceID string) *runnerRecoveryState {
	candidate := &runnerRecoveryState{registry: r, deviceID: deviceID}
	actual, _ := r.recovering.LoadOrStore(deviceID, candidate)
	return actual.(*runnerRecoveryState)
}

func (r *AgentRegistry) joinRecovery(deviceID string) (*runnerRecoveryState, *runnerRecoveryFlight, runnerRecoveryRole) {
	for {
		state := r.recoveryState(deviceID)
		state.mu.Lock()
		if state.flight == nil {
			current, loaded := r.recovering.Load(deviceID)
			if !loaded || current != state {
				state.mu.Unlock()
				continue
			}
			flight := &runnerRecoveryFlight{
				signal:  make(chan struct{}),
				cleared: make(chan struct{}),
				phase:   runnerRecoveryRunning,
			}
			state.flight = flight
			state.mu.Unlock()
			return state, flight, runnerRecoveryLeader
		}
		flight := state.flight
		if flight.phase == runnerRecoveryCompleted {
			state.mu.Unlock()
			return state, flight, runnerRecoveryWaitClear
		}
		flight.waiters++
		state.mu.Unlock()
		return state, flight, runnerRecoveryWaiter
	}
}

func (s *runnerRecoveryState) handOffCanceled(flight *runnerRecoveryFlight) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.flight != flight || flight.phase != runnerRecoveryRunning || flight.waiters == 0 {
		return false
	}
	previousSignal := flight.signal
	flight.phase = runnerRecoveryAwaitingLeader
	flight.allowLeaderTakeover = true
	flight.signal = make(chan struct{})
	close(previousSignal)
	return true
}

func (s *runnerRecoveryState) complete(flight *runnerRecoveryFlight, device contracts.Device, err error) {
	s.mu.Lock()
	flight.device = device
	flight.err = err
	flight.phase = runnerRecoveryCompleted
	close(flight.signal)
	s.retireLocked(flight)
	s.mu.Unlock()
}

func (s *runnerRecoveryState) consume(flight *runnerRecoveryFlight) (contracts.Device, error) {
	s.mu.Lock()
	device, err := flight.device, flight.err
	flight.waiters--
	s.retireLocked(flight)
	s.mu.Unlock()
	return device, err
}

func (s *runnerRecoveryState) cancelWait(flight *runnerRecoveryFlight) {
	s.mu.Lock()
	flight.waiters--
	if flight.phase == runnerRecoveryAwaitingLeader && flight.waiters == 0 {
		flight.phase = runnerRecoveryCompleted
		close(flight.signal)
	}
	s.retireLocked(flight)
	s.mu.Unlock()
}

func (s *runnerRecoveryState) retireLocked(flight *runnerRecoveryFlight) {
	if flight.phase != runnerRecoveryCompleted || flight.waiters != 0 || s.flight != flight {
		return
	}
	s.flight = nil
	s.registry.recovering.CompareAndDelete(s.deviceID, s)
	close(flight.cleared)
}

// recoverRunner rebuilds the runner once per device when the transport proves
// it dead. The singleflight per device keeps concurrent callers — an in-flight
// case, a Studio observer, a capture probe — from each starting their own
// preparation for the same death. Lookup, result publication, removal and
// wakeup are one state transition: a replacement flight cannot start until
// every joined waiter has captured this flight's result, so waiters cannot be
// handed a session that a later recovery already replaced. A subsequent death
// starts a fresh flight once the completed one has been retired.
//
// Waiters stop waiting on their own context cancellation or deadline, and check
// the context again after the flight completes. If a leader fails because its
// own context ended, active waiters may take over once; a second failure
// propagates instead of retrying indefinitely. A leader panic wakes waiters
// with an error, clears the flight and still propagates the panic. A caller
// whose retry still fails receives the real error rather than another rebuild,
// so a genuinely unrecoverable device surfaces instead of looping.
//
// A cell inside a run calls this while its batch owns the device write lease.
// The idle-device preparer cannot take a second hold and refuses with
// DEVICE_BUSY. That refusal belongs to the recovery, not to the operation
// being observed, so the original transport cause is returned unchanged: the
// cell fails with what its call actually met, and the batch rebuilds through
// the held-lease path after the cell ends.
func (r *AgentRegistry) recoverRunner(ctx context.Context, d contracts.Device, cause error) (contracts.Device, error) {
	if !SupportsRunnerRecovery(d) {
		return contracts.Device{}, cause
	}
	reprepare := r.repreparer()
	if reprepare == nil {
		return contracts.Device{}, cause
	}
	slog.WarnContext(ctx, "runner_death_detected", "deviceId", d.DeviceID, "preparationId", d.PreparationID, "causes", FailureCauses(cause))
	for {
		state, flight, role := r.joinRecovery(d.DeviceID)
		switch role {
		case runnerRecoveryLeader:
			return r.leadRunnerRecovery(ctx, d, cause, state, flight, reprepare, true)
		case runnerRecoveryWaitClear:
			select {
			case <-ctx.Done():
				return contracts.Device{}, ctx.Err()
			case <-flight.cleared:
			}
			if err := ctx.Err(); err != nil {
				return contracts.Device{}, err
			}
		case runnerRecoveryWaiter:
			return r.waitRunnerRecovery(ctx, d, cause, state, flight, reprepare)
		}
	}
}

func (r *AgentRegistry) waitRunnerRecovery(
	ctx context.Context,
	d contracts.Device,
	cause error,
	state *runnerRecoveryState,
	flight *runnerRecoveryFlight,
	reprepare RunnerDeathRepreparer,
) (contracts.Device, error) {
	for {
		state.mu.Lock()
		if flight.phase == runnerRecoveryCompleted {
			state.mu.Unlock()
			device, err := state.consume(flight)
			if ctxErr := ctx.Err(); ctxErr != nil {
				return contracts.Device{}, ctxErr
			}
			if err != nil {
				slog.WarnContext(ctx, "reprepare_failed", "deviceId", d.DeviceID, "causes", FailureCauses(err))
				if errors.Is(err, occupy.ErrBusy) {
					return contracts.Device{}, cause
				}
				return contracts.Device{}, err
			}
			slog.InfoContext(ctx, "reprepare_succeeded", "deviceId", d.DeviceID, "preparationId", device.PreparationID)
			return device, nil
		}
		if flight.phase == runnerRecoveryAwaitingLeader && flight.allowLeaderTakeover && ctx.Err() == nil {
			flight.allowLeaderTakeover = false
			flight.phase = runnerRecoveryRunning
			flight.waiters--
			state.mu.Unlock()
			return r.leadRunnerRecovery(ctx, d, cause, state, flight, reprepare, false)
		}
		signal := flight.signal
		state.mu.Unlock()
		select {
		case <-ctx.Done():
			state.cancelWait(flight)
			return contracts.Device{}, ctx.Err()
		case <-signal:
		}
	}
}

func (r *AgentRegistry) leadRunnerRecovery(
	ctx context.Context,
	d contracts.Device,
	cause error,
	state *runnerRecoveryState,
	flight *runnerRecoveryFlight,
	reprepare RunnerDeathRepreparer,
	canHandOff bool,
) (contracts.Device, error) {
	completed := false
	defer func() {
		if !completed {
			state.complete(flight, contracts.Device{}, errRunnerRecoveryPanicked)
		}
	}()
	slog.InfoContext(ctx, "reprepare_started", "deviceId", d.DeviceID)
	device, err := reprepare(ctx, d.DeviceID)
	if err != nil && canHandOff && recoveryLeaderCanceled(ctx, err) && state.handOffCanceled(flight) {
		completed = true
		slog.WarnContext(ctx, "reprepare_failed", "deviceId", d.DeviceID, "causes", FailureCauses(err))
		return contracts.Device{}, err
	}
	state.complete(flight, device, err)
	completed = true
	if err != nil {
		slog.WarnContext(ctx, "reprepare_failed", "deviceId", d.DeviceID, "causes", FailureCauses(err))
		if errors.Is(err, occupy.ErrBusy) {
			return contracts.Device{}, cause
		}
		return contracts.Device{}, err
	}
	slog.InfoContext(ctx, "reprepare_succeeded", "deviceId", d.DeviceID, "preparationId", device.PreparationID)
	return device, nil
}

func recoveryLeaderCanceled(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	ctxErr := ctx.Err()
	if ctxErr == nil {
		return false
	}
	return errors.Is(err, ctxErr) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// retryIdempotent reruns one read-only transport operation after a runner
// rebuild. Reads are idempotent by nature: repeating an observe can never
// double-apply device state the way a repeated tap could, so a proven-dead
// runner justifies one transparent retry when the caller is outside a run and
// the idle-device rebuild can take its own write hold. Inside a run the batch
// already holds that lease: the rebuild is refused and the original transport
// failure is returned, leaving the honest verdict to the batch after the
// cell. Input is never retried here — act goes through recoverAct, which
// respects the written-bytes boundary.
func (r *AgentRegistry) retryIdempotent(ctx context.Context, d contracts.Device, cause error, operation func(contracts.Device) error) error {
	if !runnerDeathForDevice(d, cause) {
		return cause
	}
	device, err := r.recoverRunner(ctx, d, cause)
	if err != nil {
		return err
	}
	return operation(device)
}

// recoverAct decides whether a failed input may be retried after a runner
// rebuild. The boundary is the written-bytes fact the transport already
// records: an act that never put a byte on the wire provably never reached the
// runner, so retrying it cannot double-inject the tap. An act whose bytes went
// out before the answer was lost may already be half-executed on the device;
// repeating it would double-tap or retype, so that failure is the caller's to
// surface, never the registry's to retry.
// Inside a batch the write lease is already held, so a dead runner's refusal
// keeps the original transport failure: the cell stays failed and its action
// result unknown, and no input is replayed.
func (r *AgentRegistry) recoverAct(ctx context.Context, d contracts.Device, cause error, operation func(contracts.Device) error) error {
	var transport *TransportError
	if !errors.As(cause, &transport) || transport.Written || !runnerDeathForDevice(d, cause) {
		return cause
	}
	// Runners treat the act's request identity — not the allocated sequence —
	// as the deduplication key, and a provably unwritten act never reached
	// that key. Rebuilding the runner starts a fresh session whose journal is
	// empty, so replaying the exact request cannot double-apply it. Acts that
	// wrote bytes before dying are never replayed: they may be half-executed.
	device, err := r.recoverRunner(ctx, d, cause)
	if err != nil {
		return err
	}
	return operation(device)
}
