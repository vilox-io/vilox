package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestInventoryBusyDeviceDoesNotBlockOtherFacts(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	first, neighbor := devices[0], devices[1]
	hold, err := a.Acquire(ctx, "w", first.DeviceID, "desktop", "manual")
	if err != nil {
		t.Fatal(err)
	}
	first, err = a.Device(ctx, first.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.missing[neighbor.DeviceID] = true
	p.mu.Unlock()
	before, _ := a.Store.Seq(ctx)
	seq, _ := strconv.ParseInt(before, 10, 64)
	lane := a.lane(first.DeviceID)
	lane.Lock()
	var unlock sync.Once
	defer unlock.Do(lane.Unlock)
	done := make(chan error, 1)
	go func() { _, err := a.List(ctx, true); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, errDeviceFactsBusy) {
			t.Fatal("busy inventory did not report its skipped device", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("inventory waited for a device lifecycle lane")
	}
	unchanged, err := a.Device(ctx, first.DeviceID)
	if err != nil || !reflect.DeepEqual(first, unchanged) || unchanged.HoldID != hold.HoldID {
		t.Fatal("busy device facts or owner changed", unchanged, err)
	}
	current, err := a.Device(ctx, neighbor.DeviceID)
	if err != nil || current.Presence.Status != "absent" || current.Control.Status != "connected" || current.Fenced {
		t.Fatal("other inventory facts were not published independently", current, err)
	}
	for _, scope := range []string{"w", "other"} {
		events, err := a.Store.Events(ctx, seq, scope, 100)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, event := range events {
			found = found || event.Kind == "device.presence_changed" && event.SubjectID == neighbor.DeviceID
			if event.Kind == "device.presence_changed" && event.SubjectID == first.DeviceID {
				t.Fatal("busy device emitted a replacement fact", scope, event)
			}
		}
		if !found {
			t.Fatal("neighbor inventory event missing", scope, events)
		}
	}
	unlock.Do(lane.Unlock)
	if _, err := a.List(ctx, true); err != nil {
		t.Fatal("next normal observation could not refresh the released lane", err)
	}
}

type delayedInventoryProvider struct {
	providers.Provider
	entered chan struct{}
	release chan struct{}
}

func (p *delayedInventoryProvider) Discover(ctx context.Context, selected ...contracts.Device) (providers.Discovery, error) {
	close(p.entered)
	select {
	case <-p.release:
		return providers.Discovery{}, errors.New("platform inventory unavailable")
	case <-ctx.Done():
		return providers.Discovery{}, ctx.Err()
	}
}

func TestInventoryPublishesFastPlatformBeforeSlowPlatformCompletes(t *testing.T) {
	a, p, devices := monitoringSetup(t)
	ctx := context.Background()
	slow := &delayedInventoryProvider{Provider: p, entered: make(chan struct{}), release: make(chan struct{})}
	a.providers["harmony"] = slow
	neighbor := devices[0]
	p.mu.Lock()
	p.missing[neighbor.DeviceID] = true
	p.mu.Unlock()
	before, _ := a.Store.Seq(ctx)
	seq, _ := strconv.ParseInt(before, 10, 64)
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := a.List(bounded, true); done <- err }()
	select {
	case <-slow.entered:
	case <-bounded.Done():
		t.Fatal("slow platform discovery never started")
	}
	waitDeviceFact(t, bounded, a, seq, neighbor.DeviceID, "device.presence_changed")
	current, err := a.Device(ctx, neighbor.DeviceID)
	if err != nil || current.Presence.Status != "absent" {
		t.Fatal("fast platform did not publish before its slow neighbor", current, err)
	}
	select {
	case err := <-done:
		t.Fatal("inventory unexpectedly completed while slow platform remained blocked", err)
	default:
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("inventory did not retain its cancellation", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("inventory ignored cancellation")
	}
}
