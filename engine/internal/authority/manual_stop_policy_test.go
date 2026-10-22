package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

type manualStopSpy struct {
	providers.Provider
	journals, fences atomic.Int32
	entered, release chan struct{}
}

func (p *manualStopSpy) Journal(ctx context.Context, d contracts.Device) (contracts.JournalProof, error) {
	if p.journals.Add(1) == 1 && p.entered != nil {
		close(p.entered)
		select {
		case <-p.release:
		case <-ctx.Done():
			return contracts.JournalProof{}, ctx.Err()
		}
	}
	return p.Provider.Journal(ctx, d)
}
func (p *manualStopSpy) Fence(ctx context.Context, d contracts.Device, epoch string) (contracts.JournalProof, error) {
	p.fences.Add(1)
	return p.Provider.Fence(ctx, d, epoch)
}

func TestDelayedManualStopCannotTouchNewManualOrRunOwner(t *testing.T) {
	for _, kind := range []string{"manual", "run"} {
		t.Run(kind, func(t *testing.T) {
			a, p, old := setup(t)
			ctx := context.Background()
			if err := a.Release(ctx, "w", old.HoldID); err != nil {
				t.Fatal(err)
			}
			current, err := a.Acquire(ctx, "w", old.DeviceID, "new-owner", kind)
			if err != nil {
				t.Fatal(err)
			}
			spy := &manualStopSpy{Provider: p}
			a.providers["android"] = spy
			before, err := a.Device(ctx, old.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			rawBefore, _ := json.Marshal(before)
			if err = a.StopManual(ctx, "w", old.DeviceID, old.HoldID, old.PrincipalID); err == nil {
				t.Fatal("delayed request stopped a new owner")
			}
			after, err := a.Device(ctx, current.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			rawAfter, _ := json.Marshal(after)
			if string(rawBefore) != string(rawAfter) || spy.journals.Load() != 0 || spy.fences.Load() != 0 {
				t.Fatal("denied old request changed device epoch/fence or made native calls")
			}
		})
	}
}

func TestManualStopRejectsForeignPrincipalAndRunKind(t *testing.T) {
	for _, which := range []string{"principal", "workspace", "run"} {
		t.Run(which, func(t *testing.T) {
			a, p, h := setup(t)
			ctx := context.Background()
			principal, workspace := h.PrincipalID, "w"
			if which == "principal" {
				principal = "foreign-principal"
			}
			if which == "workspace" {
				workspace = "foreign-workspace"
			}
			if which == "run" {
				h.OwnerKind = "run"
				_ = a.Store.Put(ctx, "hold", h.HoldID, "w", h)
			}
			spy := &manualStopSpy{Provider: p}
			a.providers["android"] = spy
			before, _ := a.Device(ctx, h.DeviceID)
			if err := a.StopManual(ctx, workspace, h.DeviceID, h.HoldID, principal); err == nil {
				t.Fatal("foreign/non-manual owner accepted")
			}
			after, _ := a.Device(ctx, h.DeviceID)
			if after.Epoch != before.Epoch || after.Fenced != before.Fenced || spy.fences.Load() != 0 || spy.journals.Load() != 0 {
				t.Fatal("denied request affected current execution")
			}
		})
	}
}

func TestCurrentManualOwnerCanFenceWithoutDiscardingUnknownInput(t *testing.T) {
	a, p, h := setup(t)
	if err := p.SetInputFault("unknown-manual-stop", "disconnect"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	obs, err := a.Observe(ctx, "w", h.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", h.HoldID, "", "unknown-manual-stop", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, obs.ObsID)
	if err == nil || !pending(input) {
		t.Fatal("isolated unknown fixture not reached")
	}
	before, _ := json.Marshal(input)
	if err = a.StopManual(ctx, "w", h.DeviceID, h.HoldID, h.PrincipalID); err != nil {
		t.Fatal("current owner could not stop", err)
	}
	var original contracts.NativeInput
	_, _ = a.Store.Get(ctx, "input", input.InputID, &original)
	after, _ := json.Marshal(original)
	if string(before) != string(after) || !pending(original) {
		t.Fatal("Stop was promoted into input settlement")
	}
	d, _ := a.Device(ctx, h.DeviceID)
	if !d.Fenced || d.HoldID != h.HoldID {
		t.Fatal("unknown original input lost its owned fence/hold")
	}
}

func TestLateStopJournalCannotRefenceOwnerAfterIndependentRecovery(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	spy := &manualStopSpy{Provider: p, entered: make(chan struct{}), release: make(chan struct{})}
	a.providers["android"] = spy
	released := false
	defer func() {
		if !released {
			close(spy.release)
		}
	}()
	done := make(chan error, 1)
	go func() { done <- a.StopManual(ctx, "w", h.DeviceID, h.HoldID, h.PrincipalID) }()
	select {
	case <-spy.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("owned stop did not reach isolated delayed native query")
	}
	// Another valid Stop and P-a close the old owner while its
	// read response is delayed. The late response cannot touch the next Run.
	if _, err := a.Stop(ctx, "w", capturedRecoveryDevice(t, a, ctx, h.DeviceID)); err != nil {
		t.Fatal(err)
	}
	if err := a.Reconcile(ctx, "w", capturedRecoveryDevice(t, a, ctx, h.DeviceID)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Acquire(ctx, "w", h.DeviceID, "new-run", "run"); err != nil {
		t.Fatal(err)
	}
	before, _ := a.Device(ctx, h.DeviceID)
	rawBefore, _ := json.Marshal(before)
	close(spy.release)
	released = true
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("old stop ignored generation change")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("old stop did not finish")
	}
	after, _ := a.Device(ctx, h.DeviceID)
	rawAfter, _ := json.Marshal(after)
	if string(rawBefore) != string(rawAfter) || spy.fences.Load() != 1 {
		t.Fatal("late old query fenced or changed the new owner")
	}
}
