package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/fake"
	"dev.vilox/engine/internal/store"
	"errors"
	"strconv"
	"sync"
	"testing"
)

type observedProvider struct {
	*fake.Multi
	mu           sync.Mutex
	missing      map[string]bool
	offline      map[string]bool
	discoveryErr bool
	entered      chan struct{}
	release      chan struct{}
}

func (p *observedProvider) Discover(ctx context.Context) ([]contracts.Device, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.discoveryErr {
		return nil, errors.New("platform enumeration unavailable")
	}
	all, err := p.Multi.Discover(ctx)
	result := []contracts.Device{}
	for _, d := range all {
		if !p.missing[d.DeviceID] {
			d.DebugTarget = d.DeviceID
			result = append(result, d)
		}
	}
	return result, err
}
func (p *observedProvider) ProbeControl(ctx context.Context, d contracts.Device) error {
	p.mu.Lock()
	offline, entered, release := p.offline[d.DeviceID], p.entered, p.release
	if entered != nil {
		p.entered = nil
	}
	p.mu.Unlock()
	if entered != nil {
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
func monitoringSetup(t *testing.T) (*Authority, *observedProvider, []contracts.Device) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, err := evidence.New(s, priv)
	if err != nil {
		t.Fatal(err)
	}
	p, err := fake.NewMulti(t.TempDir(), 3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	observed := &observedProvider{Multi: p, missing: map[string]bool{}, offline: map[string]bool{}}
	a := New(s, ev, priv, []providers.Provider{observed})
	for _, id := range []string{"w", "other"} {
		if err = s.Put(ctx, "workspace", id, id, contracts.Workspace{WorkspaceID: id, Apps: map[string]string{"fake": "dev.vilox.fixture"}, Policy: map[string]any{}, Privacy: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	devices, err := a.List(ctx, true)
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
	if current.Presence.Status != "absent" || current.Control.Status != "offline" || current.HoldID != hold.HoldID || current.Epoch != epoch || current.Fenced {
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
		if current.Control.Status != "ready" {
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
		if current.Presence.Status != "unknown" || current.Control.Status != "ready" || current.Fenced {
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
	if current.Presence.Status != "absent" || current.Control.Status != "ready" {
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
	go func() { done <- a.probeControl(ctx, before) }()
	<-entered
	current, _ := a.Device(ctx, before.DeviceID)
	current.ProviderInstance = "replacement"
	current.Control = contracts.DeviceControl{Status: "unprepared", Basis: "replacement requires preparation"}
	if err := a.Store.Put(ctx, "device", current.DeviceID, "", current); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	after, _ := a.Device(ctx, current.DeviceID)
	if after.ProviderInstance != "replacement" || after.Control.Status != "unprepared" {
		t.Fatal("old health response revived a new binding", after)
	}
}
func TestHealthRecoveryCannotEraseDispatchedUnknownOrReplayIt(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	obs, err := a.Observe(ctx, "w", hold.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", hold.HoldID, "", "unknown-disconnect", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}, "fault": "disconnect"}, obs.ObsID)
	if err == nil || !pending(input) {
		t.Fatal(input, err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	current, _ := a.Device(ctx, hold.DeviceID)
	if !current.Fenced || current.HoldID != hold.HoldID || current.ActiveInputID != input.InputID {
		t.Fatal("healthy transport erased uncertain effect", current)
	}
	again, err := a.Input(ctx, "w", hold.HoldID, "", input.InputID, "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}, "fault": "disconnect"}, obs.ObsID)
	if err == nil || !pending(again) {
		t.Fatal(again, err)
	}
	rows, _ := a.Store.List(ctx, "input", "w")
	if len(rows) != 1 {
		t.Fatal("unknown action replayed", len(rows))
	}
}
