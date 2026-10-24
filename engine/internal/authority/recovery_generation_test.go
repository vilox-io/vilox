package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func capturedRecoveryDevice(t *testing.T, a *Authority, ctx context.Context, device string) contracts.Device {
	t.Helper()
	d, err := a.Device(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

type recoveryGenerationProvider struct {
	*manualStopSpy
	reattaches    atomic.Int32
	attachEntered chan struct{}
	attachRelease chan struct{}
}

func (p *recoveryGenerationProvider) Reattach(ctx context.Context, d contracts.Device, _ contracts.PreparationRecord) (contracts.Device, error) {
	p.reattaches.Add(1)
	if p.attachEntered != nil {
		close(p.attachEntered)
		select {
		case <-p.attachRelease:
		case <-ctx.Done():
			return d, ctx.Err()
		}
	}
	return d, nil
}

func recoveryGenerationFixture(t *testing.T, a *Authority, base providers.Provider) *recoveryGenerationProvider {
	t.Helper()
	p := &recoveryGenerationProvider{manualStopSpy: &manualStopSpy{Provider: base}}
	a.providers["android"] = p
	return p
}

func waitRecoveryBoundary(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("recovery did not reach the controlled native boundary")
	}
}

func TestCapturedRecoveryCannotAdoptReplacementOrNewHolder(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(map[bool]string{true: "old-holder", false: "initially-unheld"}[held], func(t *testing.T) {
			a, base, old := setup(t)
			completedBindingFixture(t, a, old.DeviceID, "w")
			ctx := context.Background()
			if !held {
				if err := a.Release(ctx, "w", old.HoldID); err != nil {
					t.Fatal(err)
				}
			}
			expected := capturedRecoveryDevice(t, a, ctx, old.DeviceID)
			if held {
				if err := a.Release(ctx, "w", old.HoldID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.Acquire(ctx, "w", old.DeviceID, "replacement", "manual"); err != nil {
				t.Fatal(err)
			}
			p := recoveryGenerationFixture(t, a, base)
			before := capturedRecoveryDevice(t, a, ctx, old.DeviceID)
			if _, err := a.Stop(ctx, "w", expected); err == nil {
				t.Fatal("old captured stop fenced a later holder")
			}
			if _, err := a.Reattach(ctx, "w", expected); err == nil {
				t.Fatal("old reattach adopted a later holder")
			}
			if err := a.Reconcile(ctx, "w", expected); err == nil {
				t.Fatal("old reconcile adopted a later holder")
			}
			after := capturedRecoveryDevice(t, a, ctx, old.DeviceID)
			if !reflect.DeepEqual(before, after) || p.reattaches.Load() != 0 || p.journals.Load() != 0 || p.fences.Load() != 0 {
				t.Fatal("denied captured generation changed state or reached native I/O")
			}
		})
	}
}

func TestReattachAwaitCannotAdoptReplacementOrNewHolder(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(map[bool]string{true: "old-holder", false: "initially-unheld"}[held], func(t *testing.T) {
			a, base, old := setup(t)
			completedBindingFixture(t, a, old.DeviceID, "w")
			ctx := context.Background()
			if !held {
				if err := a.Release(ctx, "w", old.HoldID); err != nil {
					t.Fatal(err)
				}
			}
			expected := capturedRecoveryDevice(t, a, ctx, old.DeviceID)
			p := recoveryGenerationFixture(t, a, base)
			p.attachEntered, p.attachRelease = make(chan struct{}), make(chan struct{})
			defer close(p.attachRelease)
			done := make(chan error, 1)
			go func() { _, err := a.Reattach(ctx, "w", expected); done <- err }()
			waitRecoveryBoundary(t, p.attachEntered)
			if held {
				if err := a.Release(ctx, "w", old.HoldID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.Acquire(ctx, "w", old.DeviceID, "replacement", "run"); err != nil {
				t.Fatal(err)
			}
			before := capturedRecoveryDevice(t, a, ctx, old.DeviceID)
			p.attachRelease <- struct{}{}
			if err := <-done; err == nil || err.Error() != "NATIVE_OWNER_CHANGED" {
				t.Fatal("reattach ignored owner replacement", err)
			}
			if after := capturedRecoveryDevice(t, a, ctx, old.DeviceID); !reflect.DeepEqual(before, after) || p.journals.Load() != 0 || p.fences.Load() != 0 {
				t.Fatal("late reattach changed or fenced the replacement")
			}
		})
	}
}

func TestCapturedRecoveryChecksAllNativeAndControlIdentityFields(t *testing.T) {
	changes := map[string]func(*contracts.Device){
		"epoch":       func(d *contracts.Device) { d.Epoch = "999" },
		"hold":        func(d *contracts.Device) { d.HoldID = "other" },
		"active":      func(d *contracts.Device) { d.ActiveInputID = "other" },
		"provider":    func(d *contracts.Device) { d.ProviderInstance = "other" },
		"controller":  func(d *contracts.Device) { d.ControllerBinding = "other" },
		"journal":     func(d *contracts.Device) { d.JournalInstanceID = "other" },
		"preparation": func(d *contracts.Device) { d.PreparationID = "other" },
		"fence":       func(d *contracts.Device) { d.Fenced = !d.Fenced },
		"connection":  func(d *contracts.Device) { d.ConnectionGeneration = "other" },
		"platform":    func(d *contracts.Device) { d.Platform = "ios" },
		"kind":        func(d *contracts.Device) { d.Kind = "simulator" },
		"hardware":    func(d *contracts.Device) { d.PlatformIdentityRef = "other" },
		"target":      func(d *contracts.Device) { d.DebugTarget = "other" },
		"boot":        func(d *contracts.Device) { d.BootIdentity = "other" },
	}
	for name, mutate := range changes {
		t.Run(name, func(t *testing.T) {
			a, base, hold := setup(t)
			completedBindingFixture(t, a, hold.DeviceID, "w")
			ctx := context.Background()
			p := recoveryGenerationFixture(t, a, base)
			before := capturedRecoveryDevice(t, a, ctx, hold.DeviceID)
			expected := before
			mutate(&expected)
			if _, err := a.Stop(ctx, "w", expected); err == nil {
				t.Fatal("changed captured identity admitted")
			}
			if _, err := a.Reattach(ctx, "w", expected); err == nil {
				t.Fatal("changed captured reattach identity admitted")
			}
			if after := capturedRecoveryDevice(t, a, ctx, hold.DeviceID); !reflect.DeepEqual(before, after) || p.reattaches.Load() != 0 || p.journals.Load() != 0 || p.fences.Load() != 0 {
				t.Fatal("identity rejection performed native I/O or changed authority")
			}
		})
	}
}

func TestReattachPreservesFenceAndNormalCapturedRecoveryWorksWithOrWithoutHold(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(map[bool]string{true: "held", false: "unheld"}[held], func(t *testing.T) {
			a, base, hold := setup(t)
			completedBindingFixture(t, a, hold.DeviceID, "w")
			ctx := context.Background()
			if !held {
				if err := a.Release(ctx, "w", hold.HoldID); err != nil {
					t.Fatal(err)
				}
			}
			p := recoveryGenerationFixture(t, a, base)
			initial := capturedRecoveryDevice(t, a, ctx, hold.DeviceID)
			attached, err := a.Reattach(ctx, "w", initial)
			if err != nil || !sameRecoveryGeneration(initial, attached) || p.fences.Load() != 0 || p.journals.Load() != 0 {
				t.Fatal("pure reattach fenced or changed its captured owner", attached, err)
			}
			stopped, err := a.Stop(ctx, "w", attached)
			if err != nil || !stopped.Fenced || stopped.HoldID != initial.HoldID {
				t.Fatal(stopped, err)
			}
			fenced, err := a.Reattach(ctx, "w", stopped)
			if err != nil || !sameRecoveryGeneration(stopped, fenced) || p.journals.Load() != 1 || p.fences.Load() != 1 {
				t.Fatal("fenced reattach performed a hidden stop", fenced, err)
			}
			if err := a.Reconcile(ctx, "w", fenced); err != nil {
				t.Fatal(err)
			}
			current := capturedRecoveryDevice(t, a, ctx, hold.DeviceID)
			if current.Fenced || current.HoldID != "" || p.journals.Load() != 2 || p.fences.Load() != 1 {
				t.Fatal("normal captured recovery did not settle its own owner", current)
			}
		})
	}
}

func TestLateReconcileJournalCannotReleaseReplacementHolder(t *testing.T) {
	a, base, hold := setup(t)
	ctx := context.Background()
	stopped, err := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID))
	if err != nil {
		t.Fatal(err)
	}
	p := &manualStopSpy{Provider: base, entered: make(chan struct{}), release: make(chan struct{})}
	a.providers["android"] = p
	defer close(p.release)
	done := make(chan error, 1)
	go func() { done <- a.Reconcile(ctx, "w", stopped) }()
	waitRecoveryBoundary(t, p.entered)
	if err := a.Reconcile(ctx, "w", stopped); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Acquire(ctx, "w", hold.DeviceID, "replacement", "manual"); err != nil {
		t.Fatal(err)
	}
	before := capturedRecoveryDevice(t, a, ctx, hold.DeviceID)
	p.release <- struct{}{}
	if err := <-done; err == nil || err.Error() != "RECOVERY_STATE_CHANGED" {
		t.Fatal("late reconcile ignored replacement holder", err)
	}
	if after := capturedRecoveryDevice(t, a, ctx, hold.DeviceID); !reflect.DeepEqual(before, after) || p.fences.Load() != 0 {
		t.Fatal("late reconcile changed or fenced replacement")
	}
}

func TestLateCapturedStopJournalCannotFenceReplacementHolder(t *testing.T) {
	a, base, hold := setup(t)
	ctx := context.Background()
	expected := capturedRecoveryDevice(t, a, ctx, hold.DeviceID)
	p := &manualStopSpy{Provider: base, entered: make(chan struct{}), release: make(chan struct{})}
	a.providers["android"] = p
	defer close(p.release)
	done := make(chan error, 1)
	go func() { _, err := a.Stop(ctx, "w", expected); done <- err }()
	waitRecoveryBoundary(t, p.entered)
	// The first stop is waiting for an old native read. A separate explicit
	// recovery closes its own generation before the replacement is acquired.
	stopped, err := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, hold.DeviceID))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Reconcile(ctx, "w", stopped); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Acquire(ctx, "w", hold.DeviceID, "replacement", "run"); err != nil {
		t.Fatal(err)
	}
	before := capturedRecoveryDevice(t, a, ctx, hold.DeviceID)
	p.release <- struct{}{}
	if err := <-done; err == nil || err.Error() != "STOP_OWNER_OR_GENERATION_CHANGED" {
		t.Fatal("late stop ignored replacement holder", err)
	}
	if after := capturedRecoveryDevice(t, a, ctx, hold.DeviceID); !reflect.DeepEqual(before, after) || p.fences.Load() != 1 {
		t.Fatal("late captured stop fenced its replacement")
	}
}
