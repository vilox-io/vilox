package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"reflect"
	"testing"
	"time"
)

func TestDelayedOwnedStopCannotFenceReplacementHolder(t *testing.T) {
	for _, kind := range []string{"manual", "run"} {
		t.Run(kind, func(t *testing.T) {
			a, provider, old := setup(t)
			ctx := context.Background()
			queued := make(chan contracts.Hold, 1)
			queued <- old // The stopping producer has captured its original grant.
			if err := a.Release(ctx, "w", old.HoldID); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Acquire(ctx, "w", old.DeviceID, "replacement", kind); err != nil {
				t.Fatal(err)
			}
			spy := &manualStopSpy{Provider: provider}
			a.providers["android"] = spy
			before, _ := a.Device(ctx, old.DeviceID)
			if err := a.StopOwned(ctx, "w", <-queued); err == nil {
				t.Fatal("delayed producer stopped the replacement holder")
			}
			after, _ := a.Device(ctx, old.DeviceID)
			if !reflect.DeepEqual(before, after) || spy.statuses.Load() != 0 || spy.stops.Load() != 0 {
				t.Fatal("rejected old owner changed the device or made a native call")
			}
		})
	}
}

func TestOwnedStopValidatesEveryHolderIdentityField(t *testing.T) {
	for _, field := range []string{"hold", "device", "owner", "kind", "principal", "workspace", "epoch", "released"} {
		t.Run(field, func(t *testing.T) {
			a, provider, current := setup(t)
			expected := current
			switch field {
			case "hold":
				expected.HoldID = "other"
			case "device":
				expected.DeviceID = "other"
			case "owner":
				expected.OwnerID = "other"
			case "kind":
				expected.OwnerKind = "run"
			case "principal":
				expected.PrincipalID = "other"
			case "workspace":
				expected.WorkspaceID = "other"
			case "epoch":
				expected.Epoch = "999"
			case "released":
				if err := a.Release(context.Background(), "w", current.HoldID); err != nil {
					t.Fatal(err)
				}
			}
			spy := &manualStopSpy{Provider: provider}
			a.providers["android"] = spy
			before, _ := a.Device(context.Background(), current.DeviceID)
			if err := a.StopOwned(context.Background(), "w", expected); err == nil {
				t.Fatal("altered holder admitted")
			}
			after, _ := a.Device(context.Background(), current.DeviceID)
			if !reflect.DeepEqual(before, after) || spy.statuses.Load() != 0 || spy.stops.Load() != 0 {
				t.Fatal("invalid owner affected the native lane")
			}
		})
	}
}

func TestLateOwnedStopResponseCannotStopReplacementSession(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	completedBindingFixture(t, a, h.DeviceID, "w")
	spy := &manualStopSpy{Provider: p, entered: make(chan struct{}), release: make(chan struct{})}
	a.providers["android"] = spy
	done := make(chan error, 1)
	go func() { done <- a.StopOwned(ctx, "w", h) }()
	waitRecoveryBoundary(t, spy.entered)
	defer func() {
		select {
		case <-spy.release:
		default:
			close(spy.release)
		}
	}()
	if _, e := a.ResetExecution(ctx, "w", capturedDevice(t, a, ctx, h.DeviceID)); e != nil {
		t.Fatal(e)
	}
	if e := a.Release(ctx, "w", h.HoldID); e != nil {
		t.Fatal(e)
	}
	if _, e := a.Acquire(ctx, "w", h.DeviceID, "replacement", "manual"); e != nil {
		t.Fatal(e)
	}
	before := capturedDevice(t, a, ctx, h.DeviceID)
	calls := spy.stops.Load()
	close(spy.release)
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("late old stop accepted replacement")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("late stop did not return")
	}
	if after := capturedDevice(t, a, ctx, h.DeviceID); !reflect.DeepEqual(before, after) || spy.stops.Load() != calls {
		t.Fatal("late stop changed replacement session")
	}
}
