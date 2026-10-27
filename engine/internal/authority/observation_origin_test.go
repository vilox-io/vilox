package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"errors"
	"reflect"
	"testing"
)

func TestObservationCannotCrossReleasedAndReacquiredHold(t *testing.T) {
	a, provider, first := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", first.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = contracts.Validate("Observation", observation); err != nil {
		t.Fatal("producer did not meet the canonical observation contract", err)
	}
	if err = a.CurrentObservation(ctx, "w", first.HoldID, observation); err != nil {
		t.Fatal("original capture rejected", err)
	}
	if err = a.Release(ctx, "w", first.HoldID); err != nil {
		t.Fatal(err)
	}
	second, err := a.Acquire(ctx, "w", first.DeviceID, first.OwnerID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.CurrentObservation(ctx, "w", second.HoldID, observation); err == nil || err.Error() != "STALE_OBSERVATION" {
		t.Fatal("reacquired owner consumed an old capture", err)
	}
	if _, err = a.Input(ctx, "w", second.HoldID, "", "old-capture", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID); err == nil || err.Error() != "STALE_OBSERVATION" {
		t.Fatal("old observation reached input admission", err)
	}
	if _, err = a.Store.Get(ctx, "input", "old-capture", new(contracts.NativeInput)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("rejected input was persisted", err)
	}
	if commands := provider.Commands(); len(commands) != 0 {

		t.Fatal("unexpected native dispatch count", commands)

	}
	current, err := a.Observe(ctx, "w", second.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	if current.Origin.HoldID != second.HoldID || current.Origin.ConnectionHash != observation.Origin.ConnectionHash {
		t.Fatal("ownership and source identity were conflated", current.Origin, observation.Origin)
	}
	if _, err = a.Input(ctx, "w", second.HoldID, "", "fresh-capture", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, current.ObsID); err != nil {
		t.Fatal("fresh capture did not retain normal input behavior", err)
	}
}

func TestObservationSourceTracksEveryControlConnectionMember(t *testing.T) {
	fields := []string{"DeviceID", "Platform", "PlatformIdentityRef", "SessionID", "PreparationID"}
	for _, field := range fields {
		t.Run(field, func(t *testing.T) {
			a, _, hold := setup(t)
			ctx := context.Background()
			observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if err != nil {
				t.Fatal(err)
			}
			d, err := a.Device(ctx, hold.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			changed := d
			value := reflect.ValueOf(&changed).Elem().FieldByName(field)
			value.SetString(value.String() + "-new")
			if sameControlConnection(d, changed) || matchesObservationOrigin(observation, changed, hold.HoldID) {
				t.Fatal("control identity omitted", field)
			}
			if err = a.Store.Put(ctx, "device", hold.DeviceID, "", changed); err != nil {
				t.Fatal(err)
			}
			for _, validate := range []func(context.Context, string, string, contracts.Observation) error{a.CurrentObservation, a.ValidateCaptureRead} {
				if err = validate(ctx, "w", hold.HoldID, observation); err == nil || err.Error() != "STALE_OBSERVATION" {
					t.Fatal("source change admitted capture", field, err)
				}
			}
		})
	}
}

func TestCarrierChangeInvalidatesInputWithoutChangingProviderOrEpoch(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	d, err := a.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.SessionID = "new-native-session"
	if err = a.Store.Put(ctx, "device", hold.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Input(ctx, "w", hold.HoldID, "", "carrier-stale", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID); err == nil || err.Error() != "DEVICE_CONTROL_UNAVAILABLE" {
		t.Fatal("unchanged provider and epoch hid a changed carrier", err)
	}
	if _, err = a.Store.Get(ctx, "input", "carrier-stale", new(contracts.NativeInput)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("stale carrier input was persisted", err)
	}
}

func TestConnectionChangeDuringObserveCannotProduceSettledCapture(t *testing.T) {
	a, provider, hold := setup(t)
	ctx := context.Background()
	slow := &slowObservation{Provider: provider, entered: make(chan struct{}), resume: make(chan struct{})}
	a.providers["android"] = slow
	type result struct {
		observation contracts.Observation
		err         error
	}
	done := make(chan result, 1)
	go func() {
		observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
		done <- result{observation, err}
	}()
	<-slow.entered
	d, err := a.Device(ctx, hold.DeviceID)
	if err == nil {
		d.SessionID = "changed-while-capturing"
		err = a.Store.Put(ctx, "device", hold.DeviceID, "", d)
	}
	close(slow.resume)
	finished := <-done
	if err != nil || finished.err != nil {
		t.Fatal(err, finished.err)
	}
	if finished.observation.AfterSettled {
		t.Fatal("old source was published as settled under the new connection")
	}
	if err = a.CurrentObservation(ctx, "w", hold.HoldID, finished.observation); err == nil {
		t.Fatal("source changed during capture but was admitted")
	}
}

func TestObservationSourceExpiryDoesNotChangeOriginalInputReceipt(t *testing.T) {
	a, provider, hold := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}
	first, err := a.Input(ctx, "w", hold.HoldID, "", "original-input", "tap", params, observation.ObsID)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Release(ctx, "w", hold.HoldID); err != nil {
		t.Fatal(err)
	}
	again, err := a.Input(ctx, "w", hold.HoldID, "", "original-input", "tap", params, observation.ObsID)
	if err != nil || !reflect.DeepEqual(first, again) {
		t.Fatal("a receipt query was turned into a new admission", first, again, err)
	}
	if commands := provider.Commands(); len(commands) != 1 {

		t.Fatal("unexpected native dispatch count", commands)

	}
}
