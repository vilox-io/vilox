package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"errors"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type observedProvider struct {
	*testdevice.Multi
	mu               sync.Mutex
	missing          map[string]bool
	offline          map[string]bool
	discoveryErr     bool
	discoveryCalls   int
	probeCalls       map[string]int
	discoveryEntered chan struct{}
	discoveryRelease chan struct{}
	entered          chan struct{}
	release          chan struct{}
	finished         chan struct{}
}

func (p *observedProvider) Discover(ctx context.Context, selected ...contracts.Device) (providers.Discovery, error) {
	p.mu.Lock()
	p.discoveryCalls++
	failed, entered, release := p.discoveryErr, p.discoveryEntered, p.discoveryRelease
	p.discoveryEntered = nil
	missing := make(map[string]bool, len(p.missing))
	for id, absent := range p.missing {
		missing[id] = absent
	}
	p.mu.Unlock()
	if entered != nil {
		close(entered)
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return providers.Discovery{}, ctx.Err()
		}
	}
	if failed {
		return providers.Discovery{}, errors.New("platform enumeration unavailable")
	}
	all, err := p.Multi.Discover(ctx, selected...)
	result := []contracts.Device{}
	for _, d := range all.Devices {
		if !missing[d.DeviceID] {
			d.DebugTarget = d.DeviceID
			result = append(result, d)
		}
	}
	all.Devices = result
	return all, err
}
func (p *observedProvider) ProbeControl(ctx context.Context, d contracts.Device) error {
	p.mu.Lock()
	if p.probeCalls == nil {
		p.probeCalls = map[string]int{}
	}
	p.probeCalls[d.DeviceID]++
	offline, entered, release, finished := p.offline[d.DeviceID], p.entered, p.release, p.finished
	if entered != nil {
		p.entered = nil
	}
	p.mu.Unlock()
	if entered != nil {
		if finished != nil {
			defer close(finished)
		}
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if offline {
		return errors.New("native transport disconnected")
	}
	return p.Multi.ProbeControl(ctx, d)
}

type unusedInventory struct {
	providers.Provider
	calls atomic.Int32
}

func (p *unusedInventory) Discover(context.Context, ...contracts.Device) (providers.Discovery, error) {
	p.calls.Add(1)
	return providers.Discovery{}, errors.New("unrelated platform tool unavailable")
}

func TestMonitorTouchesOnlyCurrentOwnersAndTheirPlatforms(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	first, idle := devices[0], devices[1]
	if _, err := a.Acquire(ctx, "w", first.DeviceID, "desktop", "manual"); err != nil {
		t.Fatal(err)
	}
	for _, device := range []contracts.Device{first, idle} {
		current, _ := a.Device(ctx, device.DeviceID)
		current.Presence.CheckedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
		current.Control.CheckedAt = current.Presence.CheckedAt
		if err := a.Store.Put(ctx, "device", current.DeviceID, "", current); err != nil {
			t.Fatal(err)
		}
	}
	idle, _ = a.Device(ctx, idle.DeviceID)
	unrelated := &unusedInventory{Provider: p}
	a.providers["ios"] = unrelated
	p.mu.Lock()
	p.discoveryCalls, p.probeCalls = 0, map[string]int{}
	entered := make(chan struct{})
	p.discoveryEntered = entered
	p.mu.Unlock()
	before, _ := a.Store.Seq(ctx)
	seq, _ := strconv.ParseInt(before, 10, 64)
	monitorCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); a.Monitor(monitorCtx) }()
	t.Cleanup(func() { cancel(); <-done })
	bounded, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	waitDeviceFact(t, bounded, a, seq, first.DeviceID, "device.control_changed")
	select {
	case <-entered:
	case <-bounded.Done():
		t.Fatal("active platform was not refreshed")
	}
	cancel()
	<-done
	if unrelated.calls.Load() != 0 {
		t.Fatal("active Android polled an unrelated unavailable platform")
	}
	p.mu.Lock()
	activeCalls, idleCalls := p.probeCalls[first.DeviceID], p.probeCalls[idle.DeviceID]
	p.mu.Unlock()
	if activeCalls == 0 || idleCalls != 0 {
		t.Fatal("control probes escaped current ownership", activeCalls, idleCalls)
	}
	after, err := a.Device(ctx, idle.DeviceID)
	if err != nil || !reflect.DeepEqual(idle, after) {
		t.Fatal("background inventory rewrote an idle device", after, err)
	}
}

func TestLastOwnerReleaseCancelsAndJoinsItsProbe(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	hold, err := a.Acquire(ctx, "w", devices[0].DeviceID, "desktop", "manual")
	if err != nil {
		t.Fatal(err)
	}
	device, _ := a.Device(ctx, hold.DeviceID)
	device.Control.CheckedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	if err := a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
		t.Fatal(err)
	}
	entered, finished := make(chan struct{}), make(chan struct{})
	p.mu.Lock()
	p.entered, p.release, p.finished = entered, make(chan struct{}), finished
	p.mu.Unlock()
	monitorCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); a.Monitor(monitorCtx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not start")
	}
	if err := a.Release(ctx, "w", hold.HoldID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("last owner release left its probe alive")
	}
}

func TestFactRefreshUsesMeasuredFreshness(t *testing.T) {
	now := time.Now()
	if got := factRefreshAt(now.Format(time.RFC3339Nano), now); !got.Equal(now.Add(monitorRefreshInterval)) {
		t.Fatal(got)
	}
	for _, value := range []string{"", "invalid", now.Add(time.Minute).Format(time.RFC3339Nano)} {
		if got := factRefreshAt(value, now); !got.Equal(now) {
			t.Fatal("unconfirmed fact was treated as fresh", got)
		}
	}
}
func monitoringSetup(t *testing.T) (*Authority, *observedProvider, []contracts.Device) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ev, err := evidence.New(s)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.NewMulti(t.TempDir(), 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	observed := &observedProvider{Multi: p, missing: map[string]bool{}, offline: map[string]bool{}}
	a := New(s, ev, []providers.Provider{observed})
	for _, id := range []string{"w", "other"} {
		if err = s.Put(ctx, "workspace", id, id, contracts.Workspace{WorkspaceID: id, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	devices, err := a.List(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	devices, err = a.List(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	return a, observed, devices
}
func TestControlMonitorDisconnectIsDeviceLocalAndPublishesProjectEvents(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	first := devices[0]
	epoch := first.Epoch
	hold, err := a.Acquire(ctx, "w", first.DeviceID, "desktop", "manual")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := a.Store.Seq(ctx)
	p.mu.Lock()
	p.missing[first.DeviceID] = true
	p.offline[first.DeviceID] = true
	p.mu.Unlock()
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	current, _ := a.Device(ctx, first.DeviceID)
	if current.Presence.Status != "absent" || current.Control.Status != "disconnected" || current.HoldID != hold.HoldID || current.Epoch != epoch || current.Fenced {
		t.Fatal("disconnect rewrote ownership/native history", current)
	}
	if _, err = a.Input(ctx, "w", hold.HoldID, "", "not-dispatched", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); err == nil {
		t.Fatal("offline input admitted")
	}
	rows, _ := a.Store.List(ctx, "input", "w")
	if len(rows) != 0 {
		t.Fatal("known disconnected source created uncertain input", rows)
	}
	for _, d := range devices[1:] {
		current, _ := a.Device(ctx, d.DeviceID)
		if current.Control.Status != "connected" {
			t.Fatal("other device interrupted", current)
		}
	}
	seq, _ := strconv.ParseInt(before, 10, 64)
	for _, scope := range []string{"w", "other"} {
		events, err := a.Store.Events(ctx, seq, scope, 50)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, event := range events {
			if event.Kind == "device.control_changed" && event.SubjectID == first.DeviceID {
				found = true
			}
		}
		if !found {
			t.Fatal("project subscriber misses global device fact", scope, events)
		}
	}
}
func TestFailedEnumerationIsUnknownAndDoesNotOverrideHealthyPinnedControl(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	p.mu.Lock()
	p.discoveryErr = true
	p.mu.Unlock()
	if _, err := a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		current, _ := a.Device(ctx, d.DeviceID)
		if current.Presence.Status != "unknown" || current.Control.Status != "connected" || current.Fenced {
			t.Fatal(current)
		}
	}
	p.mu.Lock()
	p.discoveryErr = false
	p.missing[devices[0].DeviceID] = true
	p.mu.Unlock()
	if _, err := a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	current, _ := a.Device(ctx, devices[0].DeviceID)
	if current.Presence.Status != "absent" || current.Control.Status != "connected" {
		t.Fatal("missing debug carrier hid healthy control", current)
	}
}
func TestLateHealthResponseCannotReviveReplacementRuntime(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	before := devices[0]
	p.mu.Lock()
	entered, release := make(chan struct{}), make(chan struct{})
	p.entered = entered
	p.release = release
	p.mu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := a.probeControl(ctx, before, false); done <- err }()
	<-entered
	current, _ := a.Device(ctx, before.DeviceID)
	current.SessionID = "replacement"
	current.Control = contracts.DeviceControl{Status: "needs_attention", Basis: "replacement requires preparation"}
	if err := a.Store.Put(ctx, "device", current.DeviceID, "", current); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	after, _ := a.Device(ctx, current.DeviceID)
	if after.SessionID != "replacement" || after.Control.Status != "needs_attention" {
		t.Fatal("old health response revived a new binding", after)
	}
}
func TestHealthRecoveryCannotEraseDispatchedUnknownOrReplayIt(t *testing.T) {
	a, p, hold := setup(t)
	if err := p.SetInputFault("unknown-disconnect", "disconnect"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	obs, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", hold.HoldID, "", "unknown-disconnect", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, obs.ObsID)
	if err == nil || input.Settlement != "interrupted" {
		t.Fatal(input, err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	current, _ := a.Device(ctx, hold.DeviceID)
	if !current.Fenced || current.HoldID != hold.HoldID || current.ActiveInputID != input.InputID {
		t.Fatal("healthy transport erased uncertain effect", current)
	}
	again, err := a.Input(ctx, "w", hold.HoldID, "", input.InputID, "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, obs.ObsID)
	if err == nil || again.Settlement != "interrupted" {
		t.Fatal(again, err)
	}
	rows, _ := a.Store.List(ctx, "input", "w")
	if len(rows) != 1 {
		t.Fatal("unknown action replayed", len(rows))
	}
}

func waitDeviceFact(t *testing.T, ctx context.Context, a *Authority, after int64, id, kind string) int64 {
	t.Helper()
	for {
		wake := a.Store.Wake()
		events, err := a.Store.Events(ctx, after, "w", 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.SubjectID == id && event.Kind == kind {
				seq, err := strconv.ParseInt(event.Seq, 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				return seq
			}
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal("device fact did not arrive", id, kind, ctx.Err())
		}
	}
}

func TestMonitorIsolatesBusyOwnerFromSlowOrFailedInventory(t *testing.T) {
	for _, mode := range []string{"slow", "failed", "refresh_busy"} {
		t.Run(mode, func(t *testing.T) {
			a, p, devices := monitoringSetup(t)
			ctx := context.Background()
			first, neighbor := devices[0], devices[1]
			hold, err := a.Acquire(ctx, "w", first.DeviceID, "desktop", "manual")
			if err != nil {
				t.Fatal(err)
			}
			neighborHold, err := a.Acquire(ctx, "w", neighbor.DeviceID, "neighbor-desktop", "manual")
			if err != nil {
				t.Fatal(err)
			}
			neighbor, _ = a.Device(ctx, neighbor.DeviceID)
			if neighbor.HoldID != neighborHold.HoldID {
				t.Fatal("neighbor is not an active independent owner")
			}
			if err := p.Devices[first.DeviceID].SetInputFault("monitor-unknown", "disconnect"); err != nil {
				t.Fatal(err)
			}
			observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if err != nil {
				t.Fatal(err)
			}
			input, err := a.Input(ctx, "w", hold.HoldID, "", "monitor-unknown", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID)
			if err == nil || input.Settlement != "interrupted" {
				t.Fatal("missing real pending test input", input, err)
			}
			first, _ = a.Device(ctx, first.DeviceID)
			beforeHold, _ := a.Hold(ctx, hold.HoldID, "w")
			beforeInputs, _ := a.Inputs(ctx, hold.OwnerID)
			neighbor.Control.CheckedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
			neighbor.Presence.CheckedAt = neighbor.Control.CheckedAt
			if err := a.Store.Put(ctx, "device", neighbor.DeviceID, "", neighbor); err != nil {
				t.Fatal(err)
			}
			if err := RequireControl(neighbor); err == nil {
				t.Fatal("test did not begin with stale neighbor control")
			}
			lane := a.lane(first.DeviceID)
			lane.Lock()
			var unlock sync.Once
			defer unlock.Do(lane.Unlock)
			p.mu.Lock()
			entered := make(chan struct{})
			if mode == "slow" {
				p.discoveryEntered, p.discoveryRelease = entered, make(chan struct{})
			}
			p.discoveryErr = mode == "failed"
			p.mu.Unlock()
			if mode == "refresh_busy" {
				a.discovery.Lock()
				defer a.discovery.Unlock()
			}
			before, _ := a.Store.Seq(ctx)
			seq, _ := strconv.ParseInt(before, 10, 64)
			monitorCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { defer close(done); a.Monitor(monitorCtx) }()
			defer func() {
				cancel()
				unlock.Do(lane.Unlock)
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("monitor did not stop after cleanup")
				}
			}()
			bounded, stop := context.WithTimeout(ctx, 8*time.Second)
			defer stop()
			if mode == "slow" {
				select {
				case <-entered:
				case <-bounded.Done():
					t.Fatal("slow inventory never started")
				}
			}
			for check := range 2 {
				seq = waitDeviceFact(t, bounded, a, seq, neighbor.DeviceID, "device.control_changed")
				current, err := a.Device(ctx, neighbor.DeviceID)
				if err != nil || RequireControl(current) != nil || current.HoldID != neighbor.HoldID || current.Fenced != neighbor.Fenced {
					t.Fatal("independent neighbor control was not refreshed", current, err)
				}
				if check == 0 {
					// A new stale fact wakes an independent active owner without
					// waiting for the ordinary ten-second refresh boundary.
					current.Control.CheckedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
					if err := a.Store.Put(ctx, "device", current.DeviceID, "", current); err != nil {
						t.Fatal(err)
					}
				}
			}
			cancel()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("cancellation waited for a busy device lane")
			}
			after, _ := a.Device(ctx, first.DeviceID)
			afterHold, _ := a.Hold(ctx, hold.HoldID, "w")
			afterInputs, _ := a.Inputs(ctx, hold.OwnerID)
			if !reflect.DeepEqual(first, after) || !reflect.DeepEqual(beforeHold, afterHold) || !reflect.DeepEqual(beforeInputs, afterInputs) {
				t.Fatal("facts monitor rewrote busy ownership or unknown input", after, afterHold, afterInputs)
			}
		})
	}
}

func TestControlProbeFollowsConnectionWithoutRewritingTaskOrUnknownInput(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	before := devices[0]
	p.mu.Lock()
	entered, release := make(chan struct{}), make(chan struct{})
	p.entered, p.release = entered, release
	p.mu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := a.probeControl(ctx, before, false); done <- err }()
	<-entered
	current, _ := a.Device(ctx, before.DeviceID)
	current.HoldID, current.ActiveInputID, current.Fenced = "new-owner", "uncertain-input", true
	current.Control.CheckedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	if err := a.Store.Put(ctx, "device", current.DeviceID, "", current); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	after, _ := a.Device(ctx, current.DeviceID)
	if RequireControl(after) != nil || after.HoldID != current.HoldID || after.ActiveInputID != current.ActiveInputID || !after.Fenced {
		t.Fatal("matching connection response lost or changed task authority", after)
	}
}

func TestLateFailedControlProbeCannotEraseValidatedNativeObservation(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	hold, err := a.Acquire(ctx, "w", devices[0].DeviceID, "owner", "manual")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := a.Device(ctx, hold.DeviceID)
	p.mu.Lock()
	entered, release := make(chan struct{}), make(chan struct{})
	p.entered, p.release = entered, release
	p.offline[before.DeviceID] = true
	p.mu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := a.probeControl(ctx, before, false); done <- err }()
	<-entered
	if _, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true}); err != nil {
		t.Fatal(err)
	}
	confirmed, _ := a.Device(ctx, before.DeviceID)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	after, _ := a.Device(ctx, before.DeviceID)
	if RequireControl(after) != nil || !reflect.DeepEqual(confirmed, after) {
		t.Fatal("older failed probe erased a later authenticated response", confirmed, after)
	}
}

func TestValidatedObservationRefreshesControlButCannotReviveReplacedConnection(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		t.Run(strconv.FormatBool(replaced), func(t *testing.T) {
			a, p, hold := setup(t)
			ctx := context.Background()
			before, _ := a.Device(ctx, hold.DeviceID)
			before.Control.CheckedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
			if err := a.Store.Put(ctx, "device", before.DeviceID, "", before); err != nil {
				t.Fatal(err)
			}
			slow := &slowObservation{Provider: p, entered: make(chan struct{}), resume: make(chan struct{})}
			a.providers["android"] = slow
			done := make(chan error, 1)
			go func() {
				_, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
				done <- err
			}()
			<-slow.entered
			if replaced {
				before.SessionID = "replacement"
				before.Control = contracts.DeviceControl{Status: "needs_attention"}
				if err := a.Store.Put(ctx, "device", before.DeviceID, "", before); err != nil {
					t.Fatal(err)
				}
			}
			close(slow.resume)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			after, _ := a.Device(ctx, before.DeviceID)
			if replaced {
				if !reflect.DeepEqual(before, after) {
					t.Fatal("old observation revived a replacement connection", after)
				}
			} else if RequireControl(after) != nil || after.HoldID != hold.HoldID {
				t.Fatal("valid native response did not refresh stale control", after)
			}
		})
	}
}

type controlReceiptProvider struct{ providers.Provider }

func (p controlReceiptProvider) ExecuteTool(_ context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.Receipt, error) {
	return contracts.Receipt{InputID: c.RequestID, Epoch: d.Epoch, SessionID: d.SessionID, Outcome: "native_settled_ok", Source: "verified_tool_receipt", TerminalBasis: "actual isolated tool completed", At: time.Now().UTC().Format(time.RFC3339Nano)}, nil
}
func TestOnlyNativeExecutionReplyConfirmsNativeControl(t *testing.T) {
	for _, tool := range []bool{false, true} {
		t.Run(strconv.FormatBool(tool), func(t *testing.T) {
			a, p, h := setup(t)
			ctx := context.Background()
			before := capturedDevice(t, a, ctx, h.DeviceID)
			if tool {
				cap := before.Capabilities["launch"]
				cap.CertaintyMode = "verified_tool_receipt"
				before.Capabilities["launch"] = cap
				a.Store.Put(ctx, "device", before.DeviceID, "", before)
			}
			a.providers["android"] = controlReceiptProvider{p}
			input, e := a.Input(ctx, "w", h.HoldID, "", "reply", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
			if e != nil || input.Settlement != "settled_ok" {
				t.Fatal(input, e)
			}
			after := capturedDevice(t, a, ctx, h.DeviceID)
			if tool {
				if !reflect.DeepEqual(before.Control, after.Control) {
					t.Fatal("tool response implied native control")
				}
			} else if after.Control.CheckedAt == before.Control.CheckedAt {
				t.Fatal("matching native reply did not refresh control")
			}
		})
	}
}
