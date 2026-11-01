package authority

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestNativePressActionsDispatchOnceAndRepeatedOperationIsOnlyAQuery(t *testing.T) {
	for _, kind := range []string{"longPress", "doubleTap"} {
		t.Run(kind, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			ctx := context.Background()
			device, err := a.Device(ctx, hold.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			capability := device.Capabilities["tap"]
			capability.Operation = kind
			device.Capabilities[kind] = capability
			if err = a.Store.Put(ctx, "device", device.DeviceID, "", device); err != nil {
				t.Fatal(err)
			}
			request := contracts.NativeActionRequest{OperationID: kind, Action: kind, Selector: map[string]any{"id": "login"}, TimeoutMs: 2000}
			result, err := a.ActionNative(ctx, "w", hold.HoldID, "", request)
			if err != nil || result.Status != "succeeded" || len(result.InputRefs) != 1 {
				t.Fatalf("%+v %v", result, err)
			}
			commands := p.inputs()
			if len(commands) != 1 || commands[0].Operation != "act" || commands[0].Params["action"].(map[string]any)["kind"] != kind {
				t.Fatalf("atomic action was decomposed or substituted: %+v", commands)
			}
			if kind == "longPress" && commands[0].Params["action"].(map[string]any)["durationMs"] != int64(1500) {
				t.Fatalf("public default duration changed: %+v", commands[0].Params)
			}
			again, err := a.ActionNative(ctx, "w", hold.HoldID, "", request)
			if err != nil || again.Status != "succeeded" || len(p.inputs()) != 1 {
				t.Fatalf("operation query dispatched again: %+v %v", again, err)
			}
		})
	}
}
