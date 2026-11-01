package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/lifecycle"
	"dev.vilox/engine/internal/store"
	"reflect"
	"testing"
)

func TestInterruptedWebFinalizerRetiresFrozenAppWithoutRewritingOrReplayingInput(t *testing.T) {
	for _, priorState := range []string{"first-retirement", "known-busy-rejection", "planned-unsubmitted"} {
		t.Run(priorState, func(t *testing.T) {
			o, r, h, _, _ := managedNetworkFixture(t, nil)
			ctx := context.Background()
			r.DefinitionHash = "definition"
			if err := o.Store.Put(ctx, "run", r.RunID, "w", r); err != nil {
				t.Fatal(err)
			}
			if err := o.Store.Put(ctx, "definition", r.DefinitionHash, "w", map[string]any{"workspaceId": "w", "config": map[string]any{"workspaceSnapshot": map[string]any{"apps": map[string]any{"android": "dev.vilox.fixture"}}}}); err != nil {
				t.Fatal(err)
			}
			// An older imported timestamp can be later than the newest admission. Only
			// canonical ledger insertion order may identify a reusable termination.
			prior := contracts.NativeInput{InputID: "prior-termination", HoldID: h.HoldID, DeviceID: h.DeviceID, OwnerID: r.RunID, Operation: "terminate", Payload: map[string]any{"app": "dev.vilox.fixture"}, Settlement: "settled_ok", SessionID: h.SessionID, CreatedAt: "2999-01-01T00:00:00Z"}
			if err := o.Store.Put(ctx, "input", prior.InputID, "w", prior); err != nil {
				t.Fatal(err)
			}
			original := contracts.NativeInput{InputID: "original-web", HoldID: h.HoldID, DeviceID: h.DeviceID, OwnerID: r.RunID, AttemptID: "web-attempt", Operation: "web.fill", Payload: map[string]any{"app": "dev.vilox.fixture"}, CertaintyMode: "verified_tool_receipt", Settlement: "interrupted", SessionID: "previous", CreatedAt: store.Now()}
			if err := o.Store.Put(ctx, "input", original.InputID, "w", original); err != nil {
				t.Fatal(err)
			}
			for _, kind := range []struct{ suffix, kind string }{{"worker", "worker_context"}, {"operations", "attempt_operations"}} {
				c := contracts.ResourceClosure{ResourceID: original.AttemptID + ":" + kind.suffix, Kind: kind.kind, OwnerScope: "attempt", OwnerID: original.AttemptID, DeviceID: h.DeviceID, Critical: true, Status: "closed", ProofRef: "fixture-source-ended"}
				if err := o.Store.Put(ctx, "closure", c.ResourceID, "w", c); err != nil {
					t.Fatal(err)
				}
			}
			h.State = "needs_attention"
			if err := o.Store.Put(ctx, "hold", h.HoldID, "w", h); err != nil {
				t.Fatal(err)
			}
			if err := o.retireDeviceExecution(ctx, "w", h); err != nil {
				t.Fatal(err)
			}

			var rejected contracts.NativeInput
			if priorState != "first-retirement" {
				rejected = contracts.NativeInput{InputID: "original-retirement", OwnerID: r.RunID, DeviceID: h.DeviceID, HoldID: h.HoldID, Operation: "terminate", Payload: map[string]any{"app": "dev.vilox.fixture"}, CertaintyMode: "native_rpc", SessionID: h.SessionID, Settlement: "rejected_before_effect", Execution: contracts.NativeExecutionReply{RequestID: "original-retirement", SessionID: h.SessionID, Status: "rejected", Code: "NATIVE_EXECUTOR_BUSY"}}
				if priorState == "planned-unsubmitted" {
					rejected.StudioState, rejected.Settlement, rejected.Execution = "planned", "not_sent", contracts.NativeExecutionReply{}
				}
				plan := lifecycle.AppRetirement{WorkspaceID: "w", RunID: r.RunID, DeviceID: h.DeviceID, HoldID: h.HoldID, DefinitionHash: r.DefinitionHash, AppID: "dev.vilox.fixture", InputID: rejected.InputID, WebInputs: []string{original.InputID}}
				if err := o.Store.Batch(ctx, []store.Doc{{Kind: "input", ID: rejected.InputID, Workspace: "w", Value: rejected}, {Kind: "app_retirement", ID: h.HoldID, Workspace: "w", Value: plan}}, "fixture", r.RunID, nil); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 2; i++ {
				if err := o.retireRunApp(ctx, r, h.DeviceID, h); err != nil {
					t.Fatal(err)
				}
			}
			inputs, err := o.Authority.Inputs(ctx, r.RunID)
			wantInputs := 3
			if priorState != "first-retirement" {
				wantInputs++
			}
			if err != nil || len(inputs) != wantInputs {
				t.Fatal("termination replayed", inputs, err)
			}

			if priorState != "first-retirement" {
				var historical contracts.NativeInput
				if _, err := o.Store.Get(ctx, "input", rejected.InputID, &historical); err != nil || !reflect.DeepEqual(historical, rejected) {
					t.Fatal("original unexecuted retirement was overwritten", historical, err)
				}
			}
			var historical contracts.NativeInput
			if _, err := o.Store.Get(ctx, "input", original.InputID, &historical); err != nil || !reflect.DeepEqual(historical, original) {
				t.Fatal("past web outcome changed", historical, err)
			}
			var closure contracts.ResourceClosure
			if _, err := o.Store.Get(ctx, "closure", lifecycle.AppRetirementResourceID(h.HoldID), &closure); err != nil || closure.Status != "closed" || closure.ProofRef == "" || closure.ProofRef == prior.InputID {
				t.Fatal(closure, err)
			}
			if err := o.Authority.Release(ctx, "w", h.HoldID); err != nil {
				t.Fatal("closed App source did not permit a future owner", err)
			}

		})
	}
}
