package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"testing"
)

func TestInputNthSurvivesRPCDecodingAndNativeNarrowing(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := contracts.DecodeJSON([]byte(`{"app":"dev.vilox.fixture","selector":{"kind":"nth","locator":{"enabled":true},"index":0}}`), &params); err != nil {
		t.Fatal(err)
	}
	result, err := a.Input(ctx, "w", hold.HoldID, "", "wire-nth", "tap", params, observation.ObsID)
	if err != nil || result.Execution.Status != "completed" || result.Execution.RequestID != "wire-nth" {
		t.Fatal("RPC integer did not reach the normal admitted native operation", result, err)
	}
}
