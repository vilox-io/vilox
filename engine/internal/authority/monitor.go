package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"sync"
	"time"
)

// The monitor restores the debug carrier and, only after a matching native
// restart_required, an idle owned executor. Unknown inputs remain fenced.
func (a *Authority) Monitor(ctx context.Context) {
	type observer struct {
		hold   string
		cancel context.CancelFunc
		done   chan struct{}
	}
	active := map[string]observer{}
	defer func() {
		for _, worker := range active {
			worker.cancel()
		}
		for _, worker := range active {
			<-worker.done
		}
	}()
	for ctx.Err() == nil {
		wake := a.Store.Wake()
		scope, err := a.Store.ControlledDevices(ctx)
		if err != nil {
			return
		}
		owners := map[string]string{}
		for _, device := range scope {
			owners[device.DeviceID] = device.HoldID
		}
		// A different phone's owner changes must not cancel this phone's
		// recovery. Each observer joins only when its own hold changes.
		for device, worker := range active {
			if owners[device] != worker.hold {
				worker.cancel()
			}
		}
		for device, worker := range active {
			if owners[device] != worker.hold {
				<-worker.done
				delete(active, device)
			}
		}
		for _, device := range scope {
			if _, exists := active[device.DeviceID]; exists {
				continue
			}
			owned, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			active[device.DeviceID] = observer{device.HoldID, cancel, done}
			go func(device contracts.Device) {
				defer close(done)
				a.monitorActive(owned, []contracts.Device{device})
			}(device)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
	}
}

func (a *Authority) monitorActive(ctx context.Context, scope []contracts.Device) {
	var observers sync.WaitGroup
	for _, device := range scope {
		for _, inventory := range []bool{true, false} {
			observers.Add(1)
			go func(device string, inventory bool) {
				defer observers.Done()
				a.monitorFacts(ctx, device, inventory)
			}(device.DeviceID, inventory)
		}
	}
	observers.Wait()
}

// Inventory and pinned control have independent budgets. A slow platform
// inventory cannot consume another device's chance to prove its live control.
const controlFactLifetime = 15 * time.Second
const controlProbeTimeout = 3 * time.Second
const monitorRetryInterval = 2 * time.Second
const monitorRefreshInterval = controlFactLifetime - controlProbeTimeout - monitorRetryInterval

// Active native replies already refresh control. Recheck only facts reaching
// their refresh boundary, and only for the currently controlled devices. Store
// notifications wake scope/deadline calculation; they do not force tool I/O.
func (a *Authority) monitorFacts(ctx context.Context, deviceID string, inventory bool) {
	retryAfter := map[string]time.Time{}
	for ctx.Err() == nil {
		wake := a.Store.Wake()
		devices, err := a.Store.ControlledDevices(ctx)
		if err != nil {
			return
		}
		now := time.Now()
		due := []contracts.Device{}
		live := map[string]bool{}
		var next time.Time
		for _, device := range devices {
			if device.DeviceID != deviceID {
				continue
			}
			live[device.DeviceID] = true
			checked := device.Presence.CheckedAt
			if !inventory {
				if device.SessionID == "" || device.Readiness["program"].Status != "ready" {
					continue
				}
				checked = device.Control.CheckedAt
			}
			at := factRefreshAt(checked, now)
			if retryAfter[device.DeviceID].After(at) {
				at = retryAfter[device.DeviceID]
			}
			if !at.After(now) {
				due = append(due, device)
			} else if next.IsZero() || at.Before(next) {
				next = at
			}
		}
		for id := range retryAfter {
			if !live[id] {
				delete(retryAfter, id)
			}
		}
		if len(due) != 0 {
			budget := 7 * time.Second
			if !inventory {
				budget = a.lifecycleSettle
			}
			cycle, cancel := context.WithTimeout(ctx, budget)
			if inventory {
				if a.discovery.TryLock() {
					_ = a.refreshInventory(cycle, due)
					a.discovery.Unlock()
				}
			} else {
				_ = a.probeControls(cycle, due)
			}
			cancel()
			// A busy lane or failed store write must not become a tight loop.
			for _, device := range due {
				retryAfter[device.DeviceID] = time.Now().Add(monitorRetryInterval)
			}
			continue
		}
		var timer *time.Timer
		var deadline <-chan time.Time
		if !next.IsZero() {
			timer = time.NewTimer(time.Until(next))
			deadline = timer.C
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-deadline:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func factRefreshAt(checked string, now time.Time) time.Time {
	at, err := time.Parse(time.RFC3339Nano, checked)
	if err != nil || at.After(now.Add(time.Second)) {
		return now
	}
	return at.Add(monitorRefreshInterval)
}
func readyControl(d contracts.Device, basis string) contracts.DeviceControl {
	return contracts.DeviceControl{Status: "connected", CheckedAt: store.Now(), Basis: basis, SessionID: d.SessionID}
}

func controlCheckedAfter(control contracts.DeviceControl, at string) bool {
	checked, err := time.Parse(time.RFC3339Nano, control.CheckedAt)
	boundary, boundaryErr := time.Parse(time.RFC3339Nano, at)
	return err == nil && boundaryErr == nil && !checked.Before(boundary)
}

// Only authenticated native responses call this, with the host response time,
// not a device clock or the time spent later retaining/masking evidence.
func confirmControl(current *contracts.Device, observed contracts.Device, at, basis string) bool {
	if current.Readiness["program"].Status != "ready" || !sameControlConnection(observed, *current) || controlCheckedAfter(current.Control, at) {
		return false
	}
	current.Control = readyControl(*current, basis)
	current.Control.CheckedAt = at
	return true
}

func RequireControl(d contracts.Device) error {
	if err := requireConnectedControl(d); err != nil {
		return err
	}
	checked, err := time.Parse(time.RFC3339Nano, d.Control.CheckedAt)
	if err != nil || time.Since(checked) > controlFactLifetime || time.Until(checked) > time.Second {
		return &Error{Code: "DEVICE_CONTROL_UNCONFIRMED", NotAdmitted: true, Settlement: "not_sent"}
	}
	return nil
}

// A native read is itself a positive response on the pinned executor session.
// It may run while the timestamped control fact is stale, then refresh that
// fact from the response. The connection and executor status must still be
// explicit; only freshness is deferred to the actual read.
func requireConnectedControl(d contracts.Device) error {
	if d.Control.Status != "connected" || d.SessionID == "" || d.Control.SessionID != d.SessionID {
		return &Error{Code: "DEVICE_CONTROL_UNAVAILABLE", NotAdmitted: true, Settlement: "not_sent"}
	}
	return nil
}

// ConfirmControl is demand-driven: a new request may refresh an expired fact,
// while idle devices need no background probes. It checks only the observed
// pinned connection once; a replacement connection is never adopted here.
func (a *Authority) ConfirmControl(ctx context.Context, observed contracts.Device) (contracts.Device, error) {
	if err := ctx.Err(); err != nil {
		return observed, err
	}
	if observed.Fenced {
		return observed, &Error{Code: "INPUT_FENCED", NotAdmitted: true, Settlement: "not_sent"}
	}
	err := RequireControl(observed)
	if err == nil || observed.Readiness["program"].Status != "ready" || observed.SessionID == "" {
		return observed, err
	}
	probe, err := a.probeControl(ctx, observed, true)
	if err != nil {
		return observed, err
	}
	current, err := a.Device(ctx, observed.DeviceID)
	if err != nil {
		return current, err
	}
	if !sameControlConnection(observed, current) {
		return current, &Error{Code: "DEVICE_CONTROL_CONNECTION_CHANGED", NotAdmitted: true, Settlement: "not_sent"}
	}
	if current.Fenced {
		return current, &Error{Code: "INPUT_FENCED", NotAdmitted: true, Settlement: "not_sent"}
	}
	err = RequireControl(current)
	if current.Control == probe.control {
		var unavailable *Error
		if errors.As(err, &unavailable) {
			unavailable.Cause = probe.cause
		}
	}
	return current, err
}

// ConfirmPinnedControl qualifies the exact capture carrier once. Unlike run
// admission, it never reconnects or restores an executor behind an approved source.
func (a *Authority) ConfirmPinnedControl(ctx context.Context, observed contracts.Device) (contracts.Device, error) {
	if err := ctx.Err(); err != nil {
		return observed, err
	}
	if observed.Fenced {
		return observed, &Error{Code: "INPUT_FENCED", NotAdmitted: true, Settlement: "not_sent"}
	}
	probe, err := a.probeControlWithRecovery(ctx, observed, true, nil)
	if err != nil {
		return observed, err
	}
	current, err := a.Device(ctx, observed.DeviceID)
	if err != nil {
		return current, err
	}
	if !samePinnedControlConnection(observed, current) {
		return current, &Error{Code: "DEVICE_CONTROL_CONNECTION_CHANGED", NotAdmitted: true, Settlement: "not_sent"}
	}
	if current.Fenced {
		return current, &Error{Code: "INPUT_FENCED", NotAdmitted: true, Settlement: "not_sent"}
	}
	err = RequireControl(current)
	if current.Control == probe.control {
		var unavailable *Error
		if errors.As(err, &unavailable) {
			unavailable.Cause = probe.cause
		}
	}
	return current, err
}

// A later capture read can fail after its preflight succeeded. Publish only
// that exact carrier's transport failure; a newer native response wins.
func (a *Authority) RecordPinnedControlFailure(ctx context.Context, observed contracts.Device, cause error) error {
	var transport *providers.TransportError
	if ctx.Err() != nil || observed.Control.Status != "connected" || !errors.As(cause, &transport) {
		return nil
	}
	lock := a.lane(observed.DeviceID)
	if err := lock.LockContext(ctx); err != nil {
		return err
	}
	defer lock.Unlock()
	var current contracts.Device
	revision, err := a.Store.Get(ctx, "device", observed.DeviceID, &current)
	if err != nil {
		return err
	}
	if !samePinnedControlConnection(observed, current) || current.Control != observed.Control {
		return nil
	}
	current.Control = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "the pinned capture carrier failed to return a native response; its source remains unresolved", SessionID: observed.SessionID}
	return a.saveDeviceFacts(ctx, current, &revision, "device.control_changed")
}

func (a *Authority) ProbeControls(ctx context.Context) error {
	devices, err := a.List(ctx, false)
	if err != nil {
		return err
	}
	return a.probeControls(ctx, devices)
}
func (a *Authority) probeControls(ctx context.Context, devices []contracts.Device) error {
	var wg sync.WaitGroup
	errorsCh := make(chan error, len(devices))
	for _, device := range devices {
		wg.Add(1)
		go func(d contracts.Device) { defer wg.Done(); _, err := a.probeControl(ctx, d, false); errorsCh <- err }(device)
	}
	wg.Wait()
	close(errorsCh)
	var result error
	for err := range errorsCh {
		result = errors.Join(result, err)
	}
	return result
}

type controlProbeResult struct {
	control contracts.DeviceControl
	cause   error
	// Present only after this call completes the exact owned recovery.
	recovered *contracts.Device
}

// A disconnected control response is a published device fact. Keep its cause
// separate from an inability to publish facts; demand admission can expose the
// original failure without making background inventory fail as a whole.
func (a *Authority) probeControl(ctx context.Context, observed contracts.Device, wait bool) (controlProbeResult, error) {
	return a.probeControlWithRecovery(ctx, observed, wait, a.restoreIdleExecutor)
}

// Run admission already owns the native lane; ordinary probes acquire it only
// for recovery. A nil restore policy permits only the original pinned carrier.
func (a *Authority) probeControlWithRecovery(ctx context.Context, observed contracts.Device, wait bool,
	restore func(context.Context, string, contracts.Device) (contracts.Device, error)) (controlProbeResult, error) {
	var result controlProbeResult
	var probeFailure error
	started := store.Now()
	next := contracts.DeviceControl{Status: "needs_attention", CheckedAt: started, Basis: "native executor has not been prepared"}
	prepared := observed.SessionID != "" && observed.Readiness["program"].Status == "ready"
	closed := false
	if prepared {
		resource, err := a.nativeSessionClosure(ctx, observed)
		if err != nil {
			return result, err
		}
		closed = nativeSessionClosed(resource, observed.DeviceID, observed.SessionID)
	}
	if closed {
		// The UI session has ended, but the same prepared carrier may still
		// own capture cleanup. It no longer needs execution liveness probes.
		probeFailure = providers.ErrNativeExecutionStopped
		next = contracts.DeviceControl{Status: "needs_attention", CheckedAt: started, Basis: "native execution is stopped; unresolved work is preserved", SessionID: observed.SessionID}
	} else if prepared {
		bounded, cancel := context.WithTimeout(ctx, controlProbeTimeout)
		provider := a.providers[observed.Platform]
		var err error
		if provider == nil {
			err = errors.New("provider unavailable")
		} else {
			err = provider.ProbeControl(bounded, observed)
		}
		cancel()
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if err == nil {
			next = readyControl(observed, "matching native executor responded on its pinned control connection")
		} else if errors.Is(err, providers.ErrNativeExecutionStopped) {
			// A matching stopped reply proves the carrier responded. Replacing
			// it would cancel other calls still closing this prepared source.
			probeFailure = err
			next = contracts.DeviceControl{Status: "needs_attention", CheckedAt: store.Now(), Basis: "native execution is stopped; unresolved work is preserved", SessionID: observed.SessionID}
		} else if restore == nil {
			probeFailure = err
			next = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "pinned native executor did not return a matching control response", SessionID: observed.SessionID}
			if errors.Is(err, ErrExecutorRestartRequired) {
				next.Status, next.Basis = "needs_attention", "the pinned native execution session must be reset; capture was not prepared"
			}
		} else {
			workspace := ""
			if observed.HoldID != "" {
				var hold contracts.Hold
				if _, readErr := a.Store.Get(ctx, "hold", observed.HoldID, &hold); readErr != nil {
					return result, readErr
				}
				workspace = hold.WorkspaceID
			}
			attached, reconnectErr := a.Reattach(ctx, workspace, observed)
			if reconnectErr == nil {
				var recovered contracts.Device
				recovered, reconnectErr = restore(ctx, workspace, attached)
				if reconnectErr == nil {
					result.recovered = &recovered
					return result, nil
				}
				observed = attached
			}
			probeFailure = errors.Join(err, reconnectErr)
			next = contracts.DeviceControl{Status: "disconnected", CheckedAt: store.Now(), Basis: "pinned native executor did not return a matching control response", SessionID: observed.SessionID}
			if errors.Is(reconnectErr, ErrExecutorRestartRequired) {
				next.Status, next.Basis = "needs_attention", "the native execution session must be reset; unresolved work is preserved"
			} else if errors.Is(reconnectErr, providers.ErrNativeExecutionStopped) {
				next.Status, next.Basis = "needs_attention", "native execution is stopped; unresolved work is preserved"
			}
		}
	}
	lock := a.lane(observed.DeviceID)
	if wait {
		if err := lock.LockContext(ctx); err != nil {
			return result, err
		}
	} else if !lock.TryLock() {
		return result, errDeviceFactsBusy
	}
	defer lock.Unlock()
	var current contracts.Device
	revision, err := a.Store.Get(ctx, "device", observed.DeviceID, &current)
	if err != nil {
		return result, err
	}
	if !sameControlConnection(observed, current) || restore == nil && !samePinnedControlConnection(observed, current) || current.Readiness["program"].Status != observed.Readiness["program"].Status {
		return result, nil
	}
	boundary := next.CheckedAt
	if next.Status != "connected" {
		// A timed-out probe cannot disprove a native response received while
		// it was outstanding, even if this failure is published later.
		boundary = started
	}
	if controlCheckedAfter(current.Control, boundary) {
		return result, nil
	}
	current.Control = next
	if err := a.saveDeviceFacts(ctx, current, &revision, "device.control_changed"); err != nil {
		return result, err
	}
	return controlProbeResult{control: next, cause: probeFailure}, nil
}
