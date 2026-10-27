package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"reflect"
	"testing"
)

func TestCapturedStopRejectsChangedHardwareSessionPreparationAndOwner(t *testing.T) {
	for _, field := range []string{"device", "hardware", "platform", "session", "preparation", "hold"} {
		t.Run(field, func(t *testing.T) {
			a, _, h := setup(t)
			ctx := context.Background()
			expected := capturedDevice(t, a, ctx, h.DeviceID)
			before := expected
			switch field {
			case "device":
				expected.DeviceID = "unknown"
			case "hardware":
				expected.PlatformIdentityRef = "another"
			case "platform":
				expected.Platform = "ios"
			case "session":
				expected.SessionID = "another"
			case "preparation":
				expected.PreparationID = "another"
			case "hold":
				expected.HoldID = "another"
			}
			if _, e := a.Stop(ctx, "w", expected); e == nil {
				t.Fatal("changed owner accepted")
			}
			if !reflect.DeepEqual(before, capturedDevice(t, a, ctx, h.DeviceID)) {
				t.Fatal("denied stop changed current device")
			}
		})
	}
}
func TestSessionResetInvalidatesOldNodeWithoutRewritingInterruptedHistory(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	completedBindingFixture(t, a, h.DeviceID, "w")
	before, e := a.Observe(ctx, "w", h.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if e != nil {
		t.Fatal(e)
	}
	old := capturedDevice(t, a, ctx, h.DeviceID)
	next, e := a.ResetExecution(ctx, "w", old)
	if e != nil {
		t.Fatal(e)
	}
	if old.SessionID == next.SessionID || next.Fenced || next.HoldID != h.HoldID {
		t.Fatal("session not replaced", next)
	}
	_, e = a.Input(ctx, "w", h.HoldID, "", "stale-node", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, before.ObsID)
	if e == nil || len(p.Commands()) != 0 {
		t.Fatal("old session node executed", e, p.Commands())
	}
}

// compile-time guard: native request/response is session-scoped, not a device result-query interface.
var _ = contracts.NativeExecutionReply{}
