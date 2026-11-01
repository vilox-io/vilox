package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"errors"
	"reflect"
	"testing"
)

func TestAuthoredInputIdentityQueriesBeforeObservationAndCannotChangeRequest(t *testing.T) {
	a, provider, hold := setup(t)
	ctx := context.Background()
	request := map[string]any{"operation": "agent.targetInput", "targetId": "target", "operationKind": "click"}
	if _, exists, err := a.PriorInputForRequest(ctx, "w", hold.HoldID, "", "model-once", request); exists || err != nil {
		t.Fatal(exists, err)
	}
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}
	first, err := a.InputForRequest(ctx, "w", hold.HoldID, "", "model-once", "tap", params, observation.ObsID, request)
	if err != nil || first.Settlement != "settled_ok" || len(first.AuthoredRequestHash) != 64 || first.PayloadHash == first.AuthoredRequestHash {
		t.Fatal(first, err)
	}
	// A repeated authored request returns its original dispatch, even if a
	// caller has since lost the old frame. It never needs another model call.
	again, exists, err := a.PriorInputForRequest(ctx, "w", hold.HoldID, "", "model-once", request)
	if err != nil || !exists || !reflect.DeepEqual(again.Execution, first.Execution) {
		t.Fatal(again, exists, err)
	}
	again, err = a.InputForRequest(ctx, "w", hold.HoldID, "", "model-once", "tap", params, "not-a-current-observation", request)
	if err != nil || again.PayloadHash != first.PayloadHash {
		t.Fatal(again, err)
	}
	for _, invalid := range []struct {
		attempt string
		request map[string]any
	}{
		{"another-attempt", request},
		{"", map[string]any{"operation": "agent.targetInput", "targetId": "another-target", "operationKind": "click"}},
	} {
		if _, _, err := a.PriorInputForRequest(ctx, "w", hold.HoldID, invalid.attempt, "model-once", invalid.request); err == nil || err.Error() != "INPUT_ID_CONFLICT" {
			t.Fatal("request/attempt identity changed", err)
		}
	}
	if _, err := a.Input(ctx, "w", hold.HoldID, "", "model-once", "tap", params, observation.ObsID); err == nil || err.Error() != "INPUT_ID_CONFLICT" {
		t.Fatal("ordinary input adopted an authored model request", err)
	}
	if commands := provider.Commands(); len(commands) != 1 {

		t.Fatal("unexpected native dispatch count", commands)

	}
}

func TestAuthoredInputUnknownRemainsQueryableAndNeverDispatchesAgain(t *testing.T) {
	a, provider, hold := setup(t)
	ctx := context.Background()
	if err := provider.SetInputFault("model-unknown", "disconnect"); err != nil {
		t.Fatal(err)
	}
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	request := map[string]any{"operation": "agent.act", "goal": "open login"}
	params := map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}
	first, err := a.InputForRequest(ctx, "w", hold.HoldID, "", "model-unknown", "tap", params, observation.ObsID, request)
	var uncertain *Error
	if !errors.As(err, &uncertain) || uncertain.Code != "NATIVE_EXECUTION_INTERRUPTED" {
		t.Fatal(first, err)
	}
	again, exists, err := a.PriorInputForRequest(ctx, "w", hold.HoldID, "", "model-unknown", request)
	if !exists || !errors.As(err, &uncertain) || uncertain.Code != "NATIVE_EXECUTION_INTERRUPTED" || again.PayloadHash != first.PayloadHash {
		t.Fatal(again, exists, err)
	}
	if _, err := a.InputForRequest(ctx, "w", hold.HoldID, "", "model-unknown", "tap", params, "new-frame", request); !errors.As(err, &uncertain) || uncertain.Code != "NATIVE_EXECUTION_INTERRUPTED" {
		t.Fatal(err)
	}
	if commands := provider.Commands(); len(commands) != 1 {

		t.Fatal("unexpected native dispatch count", commands)

	}
	device, err := a.Device(ctx, hold.DeviceID)
	if err != nil || !device.Fenced {
		t.Fatal(device, err)
	}
}
