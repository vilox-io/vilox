package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"errors"
	"sync"
	"time"
)

// The monitor observes the actual native executor. It never installs, replays,
// reconnects, changes the selected carrier or advances an input fence.
func (a *Authority) Monitor(ctx context.Context) {
	for ctx.Err() == nil {
		wake := a.Store.Wake()
		active, err := a.Store.HasLiveDeviceHolds(ctx)
		if err != nil {
			return
		}
		if active {
			a.monitorHeld(ctx)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
	}
}

// One scope owns the active observers and joins them before going idle. Keeping
// their lifetime local avoids a detached observer or a lost cancellation path.
func (a *Authority) monitorHeld(ctx context.Context) {
	scope, err := a.Store.ControlledDevices(ctx)
	if err != nil || len(scope) == 0 {
		return
	}
	owned, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); a.monitorActive(owned) }()
	defer func() { cancel(); <-done }()
	for ctx.Err() == nil {
		wake := a.Store.Wake()
		current, err := a.Store.ControlledDevices(ctx)
		if err != nil || !sameMonitorScope(scope, current) {
			return
		}
		select {
		case <-ctx.Done():
		case <-wake:
		}
	}
}

func sameMonitorScope(a, b []contracts.Device) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].HoldID != b[i].HoldID || !sameControlConnection(a[i], b[i]) || a[i].Readiness["program"].Status != b[i].Readiness["program"].Status {
			return false
		}
	}
	return true
}

func (a *Authority) monitorActive(ctx context.Context) {
	var observers sync.WaitGroup
	for _, inventory := range []bool{true, false} {
		observers.Add(1)
		go func(inventory bool) {
			defer observers.Done()
			a.monitorFacts(ctx, inventory)
		}(inventory)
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
func (a *Authority) monitorFacts(ctx context.Context, inventory bool) {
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
			live[device.DeviceID] = true
			checked := device.Presence.CheckedAt
			if !inventory {
				if device.ProviderInstance == "" || device.JournalInstanceID == "" || device.ControllerBinding == "" || device.Readiness["program"].Status != "ready" {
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
			cycle, cancel := context.WithTimeout(ctx, 7*time.Second)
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
	return contracts.DeviceControl{Status: "ready", CheckedAt: store.Now(), Basis: basis, ProviderInstance: d.ProviderInstance, JournalInstanceID: d.JournalInstanceID, ControllerBinding: d.ControllerBinding}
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
	if d.Control.Status != "ready" || d.Control.ProviderInstance != d.ProviderInstance || d.Control.JournalInstanceID != d.JournalInstanceID || d.Control.ControllerBinding != d.ControllerBinding {
		return &Error{Code: "DEVICE_CONTROL_UNAVAILABLE", NotAdmitted: true, Settlement: "not_sent"}
	}
	checked, err := time.Parse(time.RFC3339Nano, d.Control.CheckedAt)
	if err != nil || time.Since(checked) > controlFactLifetime || time.Until(checked) > time.Second {
		return &Error{Code: "DEVICE_CONTROL_UNCONFIRMED", NotAdmitted: true, Settlement: "not_sent"}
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
	if err == nil || observed.Readiness["program"].Status != "ready" || observed.ProviderInstance == "" || observed.JournalInstanceID == "" || observed.ControllerBinding == "" {
		return observed, err
	}
	if err = a.probeControl(ctx, observed, true); err != nil {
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
	return current, RequireControl(current)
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
		go func(d contracts.Device) { defer wg.Done(); errorsCh <- a.probeControl(ctx, d, false) }(device)
	}
	wg.Wait()
	close(errorsCh)
	var result error
	for err := range errorsCh {
		result = errors.Join(result, err)
	}
	return result
}
func (a *Authority) probeControl(ctx context.Context, observed contracts.Device, wait bool) error {
	started := store.Now()
	next := contracts.DeviceControl{Status: "unprepared", CheckedAt: started, Basis: "native executor has not been prepared"}
	if observed.ProviderInstance != "" && observed.JournalInstanceID != "" && observed.ControllerBinding != "" && observed.Readiness["program"].Status == "ready" {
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
			return ctx.Err()
		}
		if err == nil {
			next = readyControl(observed, "matching native executor responded on its pinned control connection")
		} else {
			next = contracts.DeviceControl{Status: "offline", CheckedAt: store.Now(), Basis: "pinned native executor did not return a matching control response", ProviderInstance: observed.ProviderInstance, JournalInstanceID: observed.JournalInstanceID, ControllerBinding: observed.ControllerBinding}
		}
	}
	lock := a.lane(observed.DeviceID)
	if wait {
		if err := lock.LockContext(ctx); err != nil {
			return err
		}
	} else if !lock.TryLock() {
		return errDeviceFactsBusy
	}
	defer lock.Unlock()
	var current contracts.Device
	revision, err := a.Store.Get(ctx, "device", observed.DeviceID, &current)
	if err != nil {
		return err
	}
	if !sameControlConnection(observed, current) || current.Readiness["program"].Status != observed.Readiness["program"].Status {
		return nil
	}
	boundary := next.CheckedAt
	if next.Status != "ready" {
		// A timed-out probe cannot disprove a native response received while
		// it was outstanding, even if this failure is published later.
		boundary = started
	}
	if controlCheckedAfter(current.Control, boundary) {
		return nil
	}
	current.Control = next
	return a.saveDeviceFacts(ctx, current, &revision, "device.control_changed")
}
