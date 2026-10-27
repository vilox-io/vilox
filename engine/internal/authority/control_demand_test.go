package authority

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func expireControl(t *testing.T, a *Authority, id string) contracts.Device {
	t.Helper()
	d, err := a.Device(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	d.Control.CheckedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	if err := a.Store.Put(context.Background(), "device", id, "", d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestControlDemandProbesOnlyTheSelectedExpiredConnection(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	for _, d := range devices {
		expireControl(t, a, d.DeviceID)
	}
	before, _ := a.Device(ctx, devices[1].DeviceID)
	p.mu.Lock()
	p.probeCalls, p.discoveryCalls = map[string]int{}, 0
	p.mu.Unlock()
	selected, _ := a.Device(ctx, devices[0].DeviceID)
	current, err := a.ConfirmControl(ctx, selected)
	if err != nil || RequireControl(current) != nil || current.HoldID != "" || current.ActiveInputID != "" || !sameControlConnection(selected, current) {
		t.Fatal("demand did not confirm the idle pinned connection", current, err)
	}
	if _, err = a.ConfirmControl(ctx, current); err != nil {
		t.Fatal(err)
	}
	after, _ := a.Device(ctx, before.DeviceID)
	p.mu.Lock()
	defer p.mu.Unlock()
	if !reflect.DeepEqual(before, after) || p.probeCalls[selected.DeviceID] != 1 || p.probeCalls[before.DeviceID] != 0 || p.discoveryCalls != 0 {
		t.Fatal("fresh demand repeated I/O or touched an unrelated device", p.probeCalls, p.discoveryCalls)
	}
}

func TestControlDemandWaitsForFactsPublicationWithoutRepeatingTheProbe(t *testing.T) {
	for _, cancelWait := range []bool{false, true} {
		t.Run(map[bool]string{false: "publish", true: "cancel"}[cancelWait], func(t *testing.T) {
			a, p, devices := monitoringSetup(t)
			observed := expireControl(t, a, devices[0].DeviceID)
			entered, release, probed := make(chan struct{}), make(chan struct{}), make(chan struct{})
			p.mu.Lock()
			p.probeCalls = map[string]int{}
			p.entered, p.release, p.finished = entered, release, probed
			p.mu.Unlock()
			lock := a.lane(observed.DeviceID)
			lock.Lock()
			locked := true
			defer func() {
				if locked {
					lock.Unlock()
				}
			}()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			finished := make(chan error, 1)
			go func() { _, err := a.ConfirmControl(ctx, observed); finished <- err }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("demand did not probe")
			}
			close(release)
			select {
			case <-probed:
			case <-time.After(5 * time.Second):
				t.Fatal("native probe did not return")
			}
			// A deliberately occupied facts transaction must queue the foreground
			// result rather than surface an internal TryLock failure to its caller.
			select {
			case err := <-finished:
				t.Fatal("foreground request skipped publication", err)
			case <-time.After(50 * time.Millisecond):
			}
			if cancelWait {
				cancel()
			} else {
				lock.Unlock()
				locked = false
			}
			select {
			case err := <-finished:
				if cancelWait && !errors.Is(err, context.Canceled) || !cancelWait && err != nil {
					t.Fatal("publication result", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("publication did not settle")
			}
			current, err := a.Device(context.Background(), observed.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			if cancelWait && !reflect.DeepEqual(current, observed) || !cancelWait && RequireControl(current) != nil {
				t.Fatal("cancelled or confirmed fact changed meaning", current)
			}
			p.mu.Lock()
			calls := p.probeCalls[observed.DeviceID]
			p.mu.Unlock()
			if calls != 1 {
				t.Fatal("facts contention repeated native I/O", calls)
			}
		})
	}
}

func TestControlDemandRejectsUnavailableAndUnpreparedSources(t *testing.T) {
	for _, mode := range []string{"offline", "fenced", "unprepared"} {
		t.Run(mode, func(t *testing.T) {
			a, p, devices := monitoringSetup(t)
			ctx := context.Background()
			d := expireControl(t, a, devices[0].DeviceID)
			p.mu.Lock()
			p.probeCalls = map[string]int{}
			p.offline[d.DeviceID] = mode == "offline"
			p.mu.Unlock()
			if mode == "fenced" {
				d.Fenced = true
			} else if mode == "unprepared" {
				d.Readiness["program"] = contracts.Readiness{Status: "blocked"}
			}
			if err := a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
				t.Fatal(err)
			}
			current, err := a.ConfirmControl(ctx, d)
			if err == nil || current.ActiveInputID != "" {
				t.Fatal("unavailable control became ready", current, err)
			}
			p.mu.Lock()
			calls := p.probeCalls[d.DeviceID]
			p.mu.Unlock()
			if mode == "offline" {
				if calls != 1 || current.Control.Status != "disconnected" {
					t.Fatal("offline demand hid the actual failed probe", calls, current)
				}
			} else if calls != 0 {
				t.Fatal("fenced/unprepared demand contacted a native source", calls)
			}
		})
	}
}

func TestControlDemandDoesNotAdoptReplacementOrPublishAfterCancellation(t *testing.T) {
	for _, mode := range []string{"replacement", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			a, p, devices := monitoringSetup(t)
			observed := expireControl(t, a, devices[0].DeviceID)
			entered, release := make(chan struct{}), make(chan struct{})
			p.mu.Lock()
			p.entered, p.release = entered, release
			p.mu.Unlock()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := a.ConfirmControl(ctx, observed); done <- err }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("control probe never entered")
			}
			want := observed
			if mode == "replacement" {
				want.SessionID = "replacement"
				want.Control.Status = "needs_attention"
				if err := a.Store.Put(ctx, "device", want.DeviceID, "", want); err != nil {
					t.Fatal(err)
				}
				close(release)
			} else {
				cancel()
			}
			err := <-done
			if mode == "cancel" && !errors.Is(err, context.Canceled) || mode == "replacement" && (err == nil || err.Error() != "DEVICE_CONTROL_CONNECTION_CHANGED") {
				t.Fatal("control demand lost its original connection or cancellation", err)
			}
			current, err := a.Device(context.Background(), want.DeviceID)
			if err != nil || !reflect.DeepEqual(current, want) {
				t.Fatal("late probe changed the source", current, err)
			}
		})
	}
}

type countedControl struct {
	providers.Provider
	probes atomic.Int32
}

func (p *countedControl) ProbeControl(ctx context.Context, d contracts.Device) error {
	p.probes.Add(1)
	return p.Provider.ProbeControl(ctx, d)
}

func TestNativeActionConfirmsExpiredControlWithoutExtraCaptures(t *testing.T) {
	a, native, hold := compoundFixture(t)
	p := &countedControl{Provider: native}
	a.providers[native.Platform()] = p
	expireControl(t, a, hold.DeviceID)
	outcome, err := a.ActionNative(context.Background(), "w", hold.HoldID, "", tapRequest("idle-action"))
	requireNativeOutcome(t, outcome, err, "succeeded")
	if p.probes.Load() != 1 || native.candidates.Load() != 1 || native.full.Load() != 1 || len(native.inputs()) != 1 {
		t.Fatal("demand capture/input cost changed", p.probes.Load(), native.candidates.Load(), native.full.Load(), native.inputs())
	}
	expireControl(t, a, hold.DeviceID)
	again, err := a.ActionNative(context.Background(), "w", hold.HoldID, "", tapRequest("idle-action"))
	requireNativeOutcome(t, again, err, "succeeded")
	if !reflect.DeepEqual(outcome, again) || p.probes.Load() != 1 || native.candidates.Load() != 1 || native.full.Load() != 1 || len(native.inputs()) != 1 {
		t.Fatal("repeated compound operation contacted the native source", again, p.probes.Load())
	}
}

func TestInputConfirmsExpiredControlButDuplicateRemainsQuery(t *testing.T) {
	a, native, hold := compoundFixture(t)
	p := &countedControl{Provider: native}
	a.providers[native.Platform()] = p
	ctx := context.Background()
	expireControl(t, a, hold.DeviceID)
	params := map[string]any{"app": "dev.vilox.fixture"}
	input, err := a.Input(ctx, "w", hold.HoldID, "", "idle-input", "launch", params, "")
	if err != nil || input.Settlement != "settled_ok" || p.probes.Load() != 1 || len(native.inputs()) != 1 {
		t.Fatal("idle input failed or repeated", input, err, p.probes.Load(), native.inputs())
	}
	expireControl(t, a, hold.DeviceID)
	again, err := a.Input(ctx, "w", hold.HoldID, "", "idle-input", "launch", params, "")
	if err != nil || !reflect.DeepEqual(input, again) || p.probes.Load() != 1 || len(native.inputs()) != 1 {
		t.Fatal("duplicate queried the device instead of the journal", again, err)
	}
}
