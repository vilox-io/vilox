package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"testing"
	"time"
)

func TestOwnerClosureRequiresStoppedNativeSessionAndActualHoldRelease(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	completedBindingFixture(t, a, h.DeviceID, "w")
	p.SetInputDelay("interrupted", 150*time.Millisecond)
	a.SetSettleTimeoutForTest(10 * time.Millisecond)
	input, e := a.Input(ctx, "w", h.HoldID, "", "interrupted", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if e == nil || input.Settlement != "interrupted" {
		t.Fatal(input, e)
	}
	original, _ := json.Marshal(input)
	if clear, e := a.OwnerDeviceClosed(ctx, "w", h.OwnerID, h.DeviceID); e != nil || clear {
		t.Fatal("active source considered closed", clear, e)
	}
	if _, e = a.Stop(ctx, "w", capturedDevice(t, a, ctx, h.DeviceID)); e != nil {
		t.Fatal(e)
	}
	if clear, e := a.OwnerDeviceClosed(ctx, "w", h.OwnerID, h.DeviceID); e != nil || clear {
		t.Fatal("native stop released host owner", clear, e)
	}
	if _, e = a.ResetExecution(ctx, "w", capturedDevice(t, a, ctx, h.DeviceID)); e != nil {
		t.Fatal(e)
	}
	if e = a.Release(ctx, "w", h.HoldID); e != nil {
		t.Fatal(e)
	}
	if clear, e := a.OwnerDeviceClosed(ctx, "w", h.OwnerID, h.DeviceID); e != nil || !clear {
		t.Fatal("closed session/hold not recognized", clear, e)
	}
	var saved contracts.NativeInput
	a.Store.Get(ctx, "input", input.InputID, &saved)
	after, _ := json.Marshal(saved)
	if string(after) != string(original) {
		t.Fatal("session closure rewrote interrupted history")
	}
}
