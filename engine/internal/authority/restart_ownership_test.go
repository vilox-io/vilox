package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"reflect"
	"testing"
)

func TestRestartInterruptsOnlyRunningInputsAndNeverReplaysThem(t *testing.T) {
	for _, state := range []string{"running", "interrupted", "settled_ok"} {
		t.Run(state, func(t *testing.T) {
			a, p, h := setup(t)
			ctx := context.Background()
			device := capturedDevice(t, a, ctx, h.DeviceID)
			input := contracts.NativeInput{InputID: "previous", OwnerID: h.OwnerID, DeviceID: h.DeviceID, SessionID: device.SessionID, Epoch: device.Epoch, Operation: "launch", Settlement: state, CertaintyMode: "native_rpc"}
			if state != "settled_ok" {
				device.ActiveInputID = input.InputID
			}
			if e := a.Store.Put(ctx, "input", input.InputID, "w", input); e != nil {
				t.Fatal(e)
			}
			if e := a.Store.Put(ctx, "device", device.DeviceID, "", device); e != nil {
				t.Fatal(e)
			}
			if e := a.Recover(ctx); e != nil {
				t.Fatal(e)
			}
			var current contracts.NativeInput
			a.Store.Get(ctx, "input", input.InputID, &current)
			if state == "running" {
				if current.Settlement != "interrupted" || current.ErrorCode != "ENGINE_RESTARTED" {
					t.Fatal(current)
				}
			} else if !reflect.DeepEqual(input, current) {
				t.Fatal("restart rewrote terminal history", current)
			}
			d := capturedDevice(t, a, ctx, h.DeviceID)
			if d.SessionID != device.SessionID || d.HoldID != h.HoldID || d.Control.Status != "disconnected" {
				t.Fatal("restart fabricated native replacement", d)
			}
			if state != "settled_ok" && !d.Fenced {
				t.Fatal("interrupted source admission reopened")
			}
			if len(p.Commands()) != 0 {
				t.Fatal("restart dispatched an operation")
			}
		})
	}
}
