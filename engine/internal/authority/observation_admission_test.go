package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"testing"
)

func TestInputGenerationRejectsRestoredHistoryWithoutInvalidatingOtherDevices(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	prior := contracts.NativeInput{InputID: "prior", OwnerID: hold.OwnerID, DeviceID: hold.DeviceID, Settlement: "settled_ok"}
	if err := a.Store.Put(ctx, "input", prior.InputID, "w", prior); err != nil {
		t.Fatal(err)
	}
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil || !observation.AfterSettled {
		t.Fatal(observation, err)
	}
	neighbor := prior
	neighbor.InputID, neighbor.DeviceID, neighbor.Settlement = "neighbor", "another-device", "unknown_in_flight"
	if err := a.Store.Put(ctx, "input", neighbor.InputID, "w", neighbor); err != nil {
		t.Fatal(err)
	}
	if err := a.CurrentObservation(ctx, "w", hold.HoldID, observation); err != nil {
		t.Fatal("another device invalidated this capture", err)
	}
	changed := prior
	changed.Settlement = "unknown_in_flight"
	for _, input := range []contracts.NativeInput{changed, prior} {
		if err := a.Store.Put(ctx, "input", input.InputID, "w", input); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.CurrentObservation(ctx, "w", hold.HoldID, observation); err == nil {
		t.Fatal("restoring an earlier input body revived its capture")
	}
	if _, err := a.Input(ctx, "w", hold.HoldID, "", "after-restored-history", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID); err == nil || err.Error() != "STALE_OBSERVATION" {
		t.Fatal("restored history admitted native input", err)
	}
}

func TestSettledInputInvalidatesAnEarlierCaptureButNotAnIdempotentQuery(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}
	first, err := a.Input(ctx, "w", hold.HoldID, "", "first", "tap", params, observation.ObsID)
	if err != nil || first.Settlement != "settled_ok" {
		t.Fatal(first, err)
	}
	if _, err := a.Input(ctx, "w", hold.HoldID, "", "second", "tap", params, observation.ObsID); err == nil || err.Error() != "STALE_OBSERVATION" {
		t.Fatal("old capture admitted after another input", err)
	}
	if repeated, err := a.Input(ctx, "w", hold.HoldID, "", "first", "tap", params, observation.ObsID); err != nil || repeated.InputID != first.InputID {
		t.Fatal("original input query was re-admitted", repeated, err)
	}
	current, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Input(ctx, "w", hold.HoldID, "", "second", "tap", params, current.ObsID); err != nil {
		t.Fatal(err)
	}
}
