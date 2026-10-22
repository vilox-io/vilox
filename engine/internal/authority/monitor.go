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
	var observers sync.WaitGroup
	for _, observe := range []func(context.Context) error{
		func(cycle context.Context) error { _, err := a.List(cycle, true); return err },
		a.ProbeControls,
	} {
		observers.Add(1)
		go func(observe func(context.Context) error) {
			defer observers.Done()
			monitorFacts(ctx, observe)
		}(observe)
	}
	observers.Wait()
}

// Inventory and pinned control have independent budgets. A slow platform
// inventory cannot consume another device's chance to prove its live control.
func monitorFacts(ctx context.Context, observe func(context.Context) error) {
	for ctx.Err() == nil {
		cycle, cancel := context.WithTimeout(ctx, 7*time.Second)
		_ = observe(cycle)
		cancel()
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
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
	if !sameControlConnection(observed, *current) || controlCheckedAfter(current.Control, at) {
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
	if err != nil || time.Since(checked) > 15*time.Second || time.Until(checked) > time.Second {
		return &Error{Code: "DEVICE_CONTROL_UNCONFIRMED", NotAdmitted: true, Settlement: "not_sent"}
	}
	return nil
}
func (a *Authority) ProbeControls(ctx context.Context) error {
	devices, err := a.List(ctx, false)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	errorsCh := make(chan error, len(devices))
	for _, device := range devices {
		wg.Add(1)
		go func(d contracts.Device) { defer wg.Done(); errorsCh <- a.probeControl(ctx, d) }(device)
	}
	wg.Wait()
	close(errorsCh)
	var result error
	for err := range errorsCh {
		result = errors.Join(result, err)
	}
	return result
}
func (a *Authority) probeControl(ctx context.Context, observed contracts.Device) error {
	started := store.Now()
	next := contracts.DeviceControl{Status: "unprepared", CheckedAt: started, Basis: "native executor has not been prepared"}
	if observed.ProviderInstance != "" && observed.JournalInstanceID != "" && observed.ControllerBinding != "" && observed.Readiness["program"].Status == "ready" {
		bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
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
	if !lock.TryLock() {
		return errDeviceFactsBusy
	}
	defer lock.Unlock()
	var current contracts.Device
	revision, err := a.Store.Get(ctx, "device", observed.DeviceID, &current)
	if err != nil {
		return err
	}
	if !sameControlConnection(observed, current) {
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
