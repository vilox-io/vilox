package orchestrator

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
)

func TestQueryAndWatchRequireTheirPurposeBeforeCapturing(t *testing.T) {
	for _, operation := range []string{"agent.query", "agent.watch"} {
		for _, projection := range []string{"tree", "pixels", "combined"} {
			t.Run(operation+"/"+projection, func(t *testing.T) {
				o, _, attempt := liveAgentAttempt(t)
				// A configured neighbor is not a fallback for the missing purpose.
				other := "generate"
				if projection == "tree" {
					other = "vision"
				}
				configureAgentModel(t, o, other, "http://127.0.0.1:1")
				principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
				_, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, operation, map[string]any{"projection": projection, "instruction": "Read visible facts", "schema": map[string]any{"type": "string"}})
				if err == nil || err.Error() != "MODEL_CAPABILITY_NOT_CONFIGURED" {
					t.Fatal(err)
				}
				rows, err := o.Store.List(context.Background(), "observation", "w")
				if err != nil || len(rows) != 0 {
					t.Fatal("unconfigured inference captured a device", len(rows), err)
				}
			})
		}
	}
}

func TestCancelledRunRejectsEveryReadOnlyPerceptionOperationBeforeWork(t *testing.T) {
	for _, deviceOnly := range []bool{false, true} {
		o, _, attempt := liveAgentAttempt(t)
		ctx := context.Background()
		var run contracts.Run
		if _, err := o.Store.Get(ctx, "run", attempt.RunID, &run); err != nil {
			t.Fatal(err)
		}
		if deviceOnly {
			run.CancelledDeviceIDs = []string{attempt.DeviceID}
		} else {
			run.CancelRequested = true
		}
		if err := o.Store.Put(ctx, "run", run.RunID, "w", run); err != nil {
			t.Fatal(err)
		}
		principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
		requests := map[string]map[string]any{
			"agent.query":    {"instruction": "Read", "schema": map[string]any{"type": "string"}, "projection": "tree"},
			"agent.watch":    {"instruction": "Watch", "schema": map[string]any{"type": "string"}, "projection": "pixels"},
			"agent.check":    {"expectation": "Visible", "obligationId": "summary"},
			"agent.locate":   {"description": "Visible search icon", "precision": "direct"},
			"agent.readText": {},
		}
		for operation, params := range requests {
			if _, err := o.Op(ctx, principal, "w", attempt.AttemptID, operation, params); err == nil || err.Error() != "ATTEMPT_CANCELLED" {
				t.Fatal(operation, deviceOnly, err)
			}
		}
		for _, kind := range []string{"observation", "input"} {
			rows, err := o.Store.List(ctx, kind, "w")
			if err != nil || len(rows) != 0 {
				t.Fatal("cancellation admitted work", kind, len(rows), err)
			}
		}
	}
}
