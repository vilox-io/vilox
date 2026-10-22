package authority

import (
	"context"
	"testing"
)

func TestSettledInputInvalidatesAnEarlierCaptureButNotAnIdempotentQuery(t *testing.T) {
	a, _, hold := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID)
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
	current, err := a.Observe(ctx, "w", hold.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Input(ctx, "w", hold.HoldID, "", "second", "tap", params, current.ObsID); err != nil {
		t.Fatal(err)
	}
}
