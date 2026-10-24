package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"testing"
)

type requestRefusalProvider struct {
	providers.Provider
	mutate func(*contracts.NativeExecutionReply)
	calls  int
}

func (p *requestRefusalProvider) Execute(_ context.Context, _ contracts.Device, c contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.calls++
	r := contracts.NativeExecutionReply{RequestID: c.RequestID, SessionID: c.SessionID, Status: "rejected", Code: "NATIVE_TARGET_CHANGED"}
	if p.mutate != nil {
		p.mutate(&r)
	}
	return r, nil
}
func TestNativeRejectionUsesMatchingReplyAndDoesNotReplay(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		t.Run(map[bool]string{false: "exact", true: "wrong-session"}[wrong], func(t *testing.T) {
			a, base, h := setup(t)
			p := &requestRefusalProvider{Provider: base}
			if wrong {
				p.mutate = func(r *contracts.NativeExecutionReply) { r.SessionID = "another" }
			}
			a.providers[base.Platform()] = p
			ctx := context.Background()
			params := map[string]any{"app": "dev.vilox.fixture"}
			input, e := a.Input(ctx, "w", h.HoldID, "", "refusal", "launch", params, "")
			if wrong {
				if e == nil || input.Settlement != "interrupted" {
					t.Fatal(input, e)
				}
			} else {
				if e != nil || input.Settlement != "rejected_before_effect" || input.Execution.Code != "NATIVE_TARGET_CHANGED" {
					t.Fatal(input, e)
				}
			}
			a.Input(ctx, "w", h.HoldID, "", "refusal", "launch", params, "")
			if p.calls != 1 || len(base.Commands()) != 0 {
				t.Fatal("reply query dispatched an effect")
			}
		})
	}
}

func TestSessionChangedRejectionIsDeterminateButDisconnectsControl(t *testing.T) {
	a, base, h := setup(t)
	p := &requestRefusalProvider{Provider: base, mutate: func(r *contracts.NativeExecutionReply) { r.Code = "NATIVE_SESSION_CHANGED" }}
	a.providers["android"] = p
	input, e := a.Input(context.Background(), "w", h.HoldID, "", "changed", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if e != nil || input.Settlement != "rejected_before_effect" || input.Execution.Code != "NATIVE_SESSION_CHANGED" {
		t.Fatal(input, e)
	}
	d := capturedDevice(t, a, context.Background(), h.DeviceID)
	if !d.Fenced || d.Control.Status != "disconnected" || d.ActiveInputID != "" {
		t.Fatal("session change rejection implied healthy control", d)
	}
	if p.calls != 1 || len(base.Commands()) != 0 {
		t.Fatal("session rejection replayed")
	}
}
