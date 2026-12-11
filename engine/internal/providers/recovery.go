package providers

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/vilox-io/vilox/engine/contracts"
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

// runnerDeathFingerprint reports whether err proves the native runner process
// or its carrier is gone, making every later call on the same preparation
// fail identically. The three stages are distinct operator facts: the tunnel
// no longer resolves, the freshly resolved address refuses the dial, or the
// runner dropped an established session. Anything else — a protocol refusal,
// a deadline, a validation failure — is the runner alive and answering, so it
// never triggers a rebuild.
func runnerDeathFingerprint(err error) bool {
	var resolution *EndpointResolutionError
	var dial *CarrierDialError
	var session *SessionBrokenError
	return errors.As(err, &resolution) || errors.As(err, &dial) || errors.As(err, &session)
}

// RunnerDeathTransport exposes the fingerprint check to the orchestrator's
// run-boundary probe. The probe and the in-call recovery must agree exactly
// on what counts as a dead runner, or the batch would rebuild on failures
// the registry correctly treats as a live runner answering.
func RunnerDeathTransport(err error) bool {
	return runnerDeathFingerprint(err)
}

// SupportsRunnerRecovery is the shared boundary for runner-death recovery.
// iOS physical runners are the only carriers proven to die mid-preparation in
// a way the authority can rebuild; other platforms must keep their original
// transport failure rather than an unsupported recovery error.
func SupportsRunnerRecovery(d contracts.Device) bool {
	return d.Platform == "ios" && d.Kind == "physical"
}

// recoverRunner rebuilds the runner once per device when the transport proves
// it dead. The singleflight per device keeps concurrent callers — an in-flight
// case, a Studio observer, a capture probe — from each starting their own
// preparation for the same death. Exactly one recovery is attempted per death;
// a caller whose retry still fails receives the real error rather than another
// rebuild, so a genuinely unrecoverable device surfaces instead of looping.
func (r *AgentRegistry) recoverRunner(ctx context.Context, d contracts.Device, cause error) (contracts.Device, error) {
	if !SupportsRunnerRecovery(d) {
		return contracts.Device{}, cause
	}
	reprepare := r.repreparer()
	if reprepare == nil {
		return contracts.Device{}, cause
	}
	slog.WarnContext(ctx, "runner_death_detected", "deviceId", d.DeviceID, "preparationId", d.PreparationID, "causes", FailureCauses(cause))
	lock, _ := r.recovering.LoadOrStore(d.DeviceID, &sync.Mutex{})
	flight := lock.(*sync.Mutex)
	flight.Lock()
	defer func() {
		flight.Unlock()
		r.recovering.Delete(d.DeviceID)
	}()
	slog.InfoContext(ctx, "reprepare_started", "deviceId", d.DeviceID)
	device, err := reprepare(ctx, d.DeviceID)
	if err != nil {
		slog.WarnContext(ctx, "reprepare_failed", "deviceId", d.DeviceID, "causes", FailureCauses(err))
		return contracts.Device{}, err
	}
	slog.InfoContext(ctx, "reprepare_succeeded", "deviceId", d.DeviceID, "preparationId", device.PreparationID)
	return device, nil
}

// retryIdempotent reruns one read-only transport operation after a runner
// rebuild. Reads are idempotent by nature: repeating an observe can never
// double-apply device state the way a repeated tap could, so a proven-dead
// runner always justifies one transparent retry. Input is never retried here —
// act goes through recoverAct, which respects the written-bytes boundary.
func (r *AgentRegistry) retryIdempotent(ctx context.Context, d contracts.Device, cause error, operation func(contracts.Device) error) error {
	if !runnerDeathFingerprint(cause) {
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
func (r *AgentRegistry) recoverAct(ctx context.Context, d contracts.Device, cause error, operation func(contracts.Device) error) error {
	var transport *TransportError
	if !errors.As(cause, &transport) || transport.Written || !runnerDeathFingerprint(cause) {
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
