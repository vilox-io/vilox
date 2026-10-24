package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"errors"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

// A completed setup is explicit even when the test has no native transport.
func completedBindingFixture(t *testing.T, a *Authority, device, workspace string) contracts.PreparationRecord {
	t.Helper()
	ctx := context.Background()
	d, err := a.Device(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	d.PreparationID = store.ID("prepare")
	r := contracts.PreparationRecord{PreparationID: d.PreparationID, WorkspaceID: workspace, DeviceID: device, Kind: "native", State: "completed", BaseDevice: d, CandidateDevice: d, BindingProof: map[string]any{"fixture": true}}
	if err = a.Store.Batch(ctx, []store.Doc{{Kind: "device", ID: device, Value: d}, {Kind: "preparation", ID: r.PreparationID, Workspace: workspace, Value: r}}, "test.prepared", device, nil); err != nil {
		t.Fatal(err)
	}
	return r
}

type bindingLifecycleProvider struct {
	*testdevice.Provider
	plans, effects, wirelessEffects, reattaches atomic.Int32
	planGate                                    func(contracts.PreparationRecord)
	attachGate                                  func(context.Context)
	mu                                          sync.Mutex
	bindings                                    []map[string]any
	closed                                      []string
	failClose                                   string
}

func (p *bindingLifecycleProvider) PlanPreparation(_ context.Context, r contracts.PreparationRecord, _ providers.Preparation) (contracts.PreparationRecord, error) {
	p.plans.Add(1)
	if r.Kind == "wireless" && p.planGate != nil {
		p.planGate(r)
	}
	providers.AddStep(&r, "fixture_bind", "fixture_transport")
	return r, nil
}
func (p *bindingLifecycleProvider) ExecutePreparation(ctx context.Context, r contracts.PreparationRecord, index int) (providers.PreparationResult, error) {
	p.effects.Add(1)
	if r.Kind == "wireless" {
		p.wirelessEffects.Add(1)
	}
	result, err := p.Provider.ExecutePreparation(ctx, r, index)
	if err != nil {
		return result, err
	}
	generation, err := strconv.Atoi("0" + r.BaseDevice.ConnectionGeneration)
	if err != nil {
		return result, err
	}
	result.Device.ConnectionGeneration = strconv.Itoa(generation + 1)
	result.Device.DebugTarget = "usb-fixture"
	if r.Kind == "wireless" {
		result.Device.DebugTarget = providers.Parameter(r, "address")
	}
	result.Binding = map[string]any{"fixtureOwner": r.PreparationID}
	result.Resources = providers.FinishedResources(r, index, "fixture-effect-complete", true)
	return result, nil
}
func (p *bindingLifecycleProvider) Reattach(ctx context.Context, d contracts.Device, preparation contracts.PreparationRecord) (contracts.Device, error) {
	p.reattaches.Add(1)
	p.mu.Lock()
	p.bindings = append(p.bindings, preparation.BindingProof)
	p.mu.Unlock()
	if p.attachGate != nil {
		p.attachGate(ctx)
	}
	return d, nil
}
func (p *bindingLifecycleProvider) ClosePreparationResource(_ context.Context, r contracts.PreparationRecord, _ contracts.ResourceClosure) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failClose == r.PreparationID {
		p.failClose = ""
		return "", errors.New("fixture producer still present")
	}
	p.closed = append(p.closed, r.PreparationID)
	return "fixture-owned-resource-closed", nil
}
func bindingLifecycleFixture(t *testing.T) (*Authority, *bindingLifecycleProvider, string) {
	t.Helper()
	a, base, hold := setup(t)
	ctx := context.Background()
	if err := a.Release(ctx, "w", hold.HoldID); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Put(ctx, "workspace", "w2", "w2", contracts.Workspace{WorkspaceID: "w2", Apps: map[string]string{"android": "dev.vilox.fixture"}}); err != nil {
		t.Fatal(err)
	}
	p := &bindingLifecycleProvider{Provider: base}
	a.providers["android"] = p
	return a, p, hold.DeviceID
}
func completedBinding(t *testing.T, a *Authority, device string) contracts.PreparationRecord {
	t.Helper()
	d := capturedRecoveryDevice(t, a, context.Background(), device)
	r, err := a.completedPreparationBinding(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPreparationBindingHasOnePublisherAcrossWorkspacesAndWirelessClosure(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	first, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.ClosePreparationResources(ctx, "w", first.Device.PreparationID); err != nil {
		t.Fatal(err)
	}
	second, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w2"})
	if err != nil || a.poisoned.Load() {
		t.Fatal("another workspace could not publish its new machine connection", second, err, a.poisoned.Load())
	}
	if _, err = a.Reattach(ctx, "w", second.Device); err != nil {
		t.Fatal("reattach incorrectly required the setup workspace", err)
	}
	if len(p.bindings) != 1 || p.bindings[0]["fixtureOwner"] != second.Device.PreparationID {
		t.Fatal("reattach did not consume the completed preparation", p.bindings)
	}
	if _, err = a.Reattach(ctx, "w", first.Device); err == nil {
		t.Fatal("closed source generation was adopted")
	}
	wireless, err := a.ConnectWireless(ctx, "w", device, providers.WirelessRequest{Address: "192.0.2.5:5555"})
	if err != nil {
		t.Fatal("wireless incorrectly required the source workspace", err)
	}
	r := completedBinding(t, a, device)
	if r.WorkspaceID != "w" || !reflect.DeepEqual(r.Dependencies, []string{second.Device.PreparationID}) || providers.Parameter(r, "sourcePreparationId") != second.Device.PreparationID {
		t.Fatal("wireless did not pin its direct source", r)
	}
	if _, err = a.Reattach(ctx, "w2", wireless); err != nil || p.bindings[1]["fixtureOwner"] != wireless.PreparationID {
		t.Fatal("wireless reattach used an old binding", err, p.bindings)
	}
	if _, err = a.ClosePreparationResources(ctx, "w", wireless.PreparationID); err != nil {
		t.Fatal("direct dependency in another workspace was not closed", err)
	}
	want := []string{first.Device.PreparationID, second.Device.PreparationID, wireless.PreparationID}
	if !reflect.DeepEqual(p.closed, want) {
		t.Fatal("source must close before its carrier", p.closed, want)
	}
	if _, err = a.ClosePreparationResources(ctx, "w", wireless.PreparationID); err != nil || !reflect.DeepEqual(p.closed, want) {
		t.Fatal("completed closure was replayed", err, p.closed)
	}
	if rows, err := a.Store.List(ctx, "native_binding", ""); err != nil || len(rows) != 0 {
		t.Fatal("duplicate binding document was published", rows, err)
	}
}

func TestPreparationBindingRejectsUnpublishedAndWrongNativeIdentityBeforeIO(t *testing.T) {
	changes := map[string]func(*contracts.PreparationRecord){
		"preparing":       func(r *contracts.PreparationRecord) { r.State = "preparing" },
		"interrupted":     func(r *contracts.PreparationRecord) { r.State = "interrupted" },
		"closing":         func(r *contracts.PreparationRecord) { r.State = "closing" },
		"closed":          func(r *contracts.PreparationRecord) { r.State = "resources_closed" },
		"record-id":       func(r *contracts.PreparationRecord) { r.PreparationID = "other" },
		"device":          func(r *contracts.PreparationRecord) { r.DeviceID = "other" },
		"candidate":       func(r *contracts.PreparationRecord) { r.CandidateDevice.DeviceID = "other" },
		"candidate-owner": func(r *contracts.PreparationRecord) { r.CandidateDevice.PreparationID = "other" },
		"provider":        func(r *contracts.PreparationRecord) { r.CandidateDevice.ProviderInstance = "other" },
		"controller":      func(r *contracts.PreparationRecord) { r.CandidateDevice.ControllerBinding = "other" },
		"journal":         func(r *contracts.PreparationRecord) { r.CandidateDevice.JournalInstanceID = "other" },
		"generation":      func(r *contracts.PreparationRecord) { r.CandidateDevice.ConnectionGeneration = "other" },
		"platform":        func(r *contracts.PreparationRecord) { r.CandidateDevice.Platform = "ios" },
		"hardware":        func(r *contracts.PreparationRecord) { r.CandidateDevice.PlatformIdentityRef = "other" },
		"kind":            func(r *contracts.PreparationRecord) { r.CandidateDevice.Kind = "simulator" },
		"carrier":         func(r *contracts.PreparationRecord) { r.CandidateDevice.DebugTarget = "other" },
		"boot":            func(r *contracts.PreparationRecord) { r.CandidateDevice.BootIdentity = "other" },
		"missing-binding": func(r *contracts.PreparationRecord) { r.BindingProof = nil },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			a, p, device := bindingLifecycleFixture(t)
			r := completedBindingFixture(t, a, device, "w")
			d := capturedRecoveryDevice(t, a, context.Background(), device)
			change(&r)
			if err := a.Store.Put(context.Background(), "preparation", d.PreparationID, "w", r); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Reattach(context.Background(), "w2", d); err == nil {
				t.Fatal("invalid binding reached reattach")
			}
			if _, err := a.ConnectWireless(context.Background(), "w2", device, providers.WirelessRequest{}); err == nil {
				t.Fatal("invalid binding reached wireless preflight")
			}
			if p.reattaches.Load() != 0 || p.plans.Load() != 0 || p.effects.Load() != 0 {
				t.Fatal("rejected binding performed native I/O")
			}
		})
	}
	t.Run("missing-owner", func(t *testing.T) {
		a, p, device := bindingLifecycleFixture(t)
		d := capturedRecoveryDevice(t, a, context.Background(), device)
		if _, err := a.Reattach(context.Background(), "w", d); err == nil {
			t.Fatal("unprepared connection reattached")
		}
		if _, err := a.ConnectWireless(context.Background(), "w", device, providers.WirelessRequest{}); err == nil || p.plans.Load() != 0 || p.reattaches.Load() != 0 {
			t.Fatal("unprepared connection reached provider", err)
		}
	})
}

func TestWirelessPreflightCannotClaimAReplacementPreparation(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	first, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	p.planGate = func(r contracts.PreparationRecord) {
		if r.BindingProof["fixtureOwner"] != first.Device.PreparationID {
			t.Error("wrong captured binding")
		}
		close(entered)
		<-release
	}
	done := make(chan error, 1)
	go func() { _, err := a.ConnectWireless(ctx, "w2", device, providers.WirelessRequest{}); done <- err }()
	waitRecoveryBoundary(t, entered)
	if _, err = a.ClosePreparationResources(ctx, "w", first.Device.PreparationID); err != nil {
		t.Fatal(err)
	}
	replacement, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w2"})
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; err == nil || p.wirelessEffects.Load() != 0 {
		t.Fatal("stale binding reached a replacement", err)
	}
	after := capturedRecoveryDevice(t, a, ctx, device)
	if !sameRecoveryGeneration(after, replacement.Device) || a.poisoned.Load() {
		t.Fatal(after, replacement.Device, a.poisoned.Load())
	}
}

func TestTwoWirelessPreflightsCanPublishOnlyOneCapturedGeneration(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	if _, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}, 2), make(chan struct{})
	p.planGate = func(contracts.PreparationRecord) { entered <- struct{}{}; <-release }
	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := a.ConnectWireless(ctx, "w2", device, providers.WirelessRequest{}); done <- err }()
	}
	waitRecoveryBoundary(t, entered)
	waitRecoveryBoundary(t, entered)
	close(release)
	success := 0
	for range 2 {
		if <-done == nil {
			success++
		}
	}
	if success != 1 || p.wirelessEffects.Load() != 1 || a.poisoned.Load() {
		t.Fatal(success, p.wirelessEffects.Load(), a.poisoned.Load())
	}
	completedBinding(t, a, device)
}

func TestReattachCannotPublishAfterItsSourceRecordStopsBeingCompleted(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	r := completedBindingFixture(t, a, device, "w")
	d := capturedRecoveryDevice(t, a, ctx, device)
	entered, release := make(chan struct{}), make(chan struct{})
	p.attachGate = func(_ context.Context) { close(entered); <-release }
	done := make(chan error, 1)
	go func() { _, err := a.Reattach(ctx, "w2", d); done <- err }()
	waitRecoveryBoundary(t, entered)
	revision, err := a.Store.Get(ctx, "preparation", r.PreparationID, &r)
	if err != nil {
		t.Fatal(err)
	}
	r.State = "closing"
	if err = a.Store.Batch(ctx, []store.Doc{{Kind: "preparation", ID: r.PreparationID, Workspace: r.WorkspaceID, Value: r, Expected: &revision}}, "test.closing", device, nil); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; err == nil || err.Error() != "PREPARATION_MUST_BE_RESOLVED" {
		t.Fatal("closed record became usable again", err)
	}
	if after := capturedRecoveryDevice(t, a, ctx, device); !reflect.DeepEqual(after, d) {
		t.Fatal("late reattach rewrote device", after, d)
	}
}

func TestPreparationCleanupCancelsAndDrainsReattachBeforeClosingItsResources(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	r := completedBindingFixture(t, a, device, "w")
	d := capturedRecoveryDevice(t, a, ctx, device)
	entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	p.attachGate = func(ctx context.Context) {
		close(entered)
		<-ctx.Done()
		close(cancelled)
		// Model a forwarded command already accepted by its tool. Cancellation
		// does not manufacture completion or let cleanup overtake that effect.
		<-release
	}
	reattached := make(chan error, 1)
	go func() { _, err := a.Reattach(ctx, "w", d); reattached <- err }()
	waitRecoveryBoundary(t, entered)
	if _, err := a.Reattach(ctx, "w", d); err == nil || err.Error() != "PREPARATION_OPERATION_IN_PROGRESS" {
		t.Fatal("concurrent reattach started another resource writer", err)
	}
	closed := make(chan error, 1)
	go func() { _, err := a.ClosePreparationResources(ctx, "w", r.PreparationID); closed <- err }()
	waitRecoveryBoundary(t, cancelled)
	var during contracts.PreparationRecord
	if _, err := a.Store.Get(ctx, "preparation", r.PreparationID, &during); err != nil {
		t.Fatal(err)
	}
	if during.State != "completed" {
		t.Fatal("cleanup overtook actual carrier restoration", during.State)
	}
	select {
	case err := <-closed:
		t.Fatal("cleanup returned before adapter drain", err)
	default:
	}
	releaseOnce.Do(func() { close(release) })
	if err := <-reattached; !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled reattach published ready", err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.Get(ctx, "preparation", r.PreparationID, &during); err != nil || during.State != "resources_closed" {
		t.Fatal("cleanup did not close after the adapter returned", during.State, err)
	}
}

func TestWirelessClosureRejectsForgedLineageAndUnrelatedSources(t *testing.T) {
	for _, mode := range []string{"missing-lineage", "wrong-lineage", "extra-source", "self-cycle", "other-device", "other-hardware", "other-generation", "same-workspace-wrong-source", "cycle", "active-hold", "wrong-workspace"} {
		t.Run(mode, func(t *testing.T) {
			a, p, device := bindingLifecycleFixture(t)
			ctx := context.Background()
			if _, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w2"}); err != nil {
				t.Fatal(err)
			}
			source := completedBinding(t, a, device)
			if _, err := a.ConnectWireless(ctx, "w", device, providers.WirelessRequest{}); err != nil {
				t.Fatal(err)
			}
			current := completedBinding(t, a, device)
			workspace := "w"
			switch mode {
			case "missing-lineage":
				delete(current.Parameters, "sourcePreparationId")
			case "wrong-lineage":
				current.Parameters["sourcePreparationId"] = "other"
			case "extra-source":
				current.Dependencies = append(current.Dependencies, source.PreparationID)
			case "self-cycle":
				current.Dependencies = []string{current.PreparationID}
				current.Parameters["sourcePreparationId"] = current.PreparationID
			case "other-device":
				source.DeviceID = "another-device"
			case "other-hardware":
				source.CandidateDevice.PlatformIdentityRef = "other-hardware"
			case "other-generation":
				source.CandidateDevice.ConnectionGeneration = "other-generation"
			case "same-workspace-wrong-source":
				decoy := source
				decoy.PreparationID = store.ID("prepare")
				decoy.WorkspaceID = "w"
				decoy.CandidateDevice.PreparationID = decoy.PreparationID
				if err := a.Store.Put(ctx, "preparation", decoy.PreparationID, "w", decoy); err != nil {
					t.Fatal(err)
				}
				current.Dependencies = []string{decoy.PreparationID}
			case "cycle":
				source.Kind = "wireless"
				source.Parameters = map[string]any{"sourcePreparationId": current.PreparationID}
				source.Dependencies = []string{current.PreparationID}
				source.BaseDevice = current.CandidateDevice
			case "active-hold":
				if _, err := a.Acquire(ctx, "w", device, "manual", "manual"); err != nil {
					t.Fatal(err)
				}
			case "wrong-workspace":
				workspace = "w2"
			}
			for _, r := range []contracts.PreparationRecord{source, current} {
				if err := a.Store.Put(ctx, "preparation", r.PreparationID, r.WorkspaceID, r); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.ClosePreparationResources(ctx, workspace, current.PreparationID); err == nil || len(p.closed) != 0 {
				t.Fatal("unrelated source was closed", err, p.closed)
			}
		})
	}
}

func TestCrossWorkspaceWirelessClosureCanResumeAfterItsDirectSourceFailure(t *testing.T) {
	a, p, device := bindingLifecycleFixture(t)
	ctx := context.Background()
	if _, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w2"}); err != nil {
		t.Fatal(err)
	}
	source := completedBinding(t, a, device)
	if _, err := a.ConnectWireless(ctx, "w", device, providers.WirelessRequest{}); err != nil {
		t.Fatal(err)
	}
	current := completedBinding(t, a, device)
	p.failClose = source.PreparationID
	r, err := a.ClosePreparationResources(ctx, "w", current.PreparationID)
	if err == nil || r.State != "needs_attention" || len(p.closed) != 0 {
		t.Fatal(r, err, p.closed)
	}
	if r, err = a.ClosePreparationResources(ctx, "w", current.PreparationID); err != nil || r.State != "resources_closed" || !reflect.DeepEqual(p.closed, []string{source.PreparationID, current.PreparationID}) {
		t.Fatal(r, err, p.closed)
	}
}
