package authority

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

type restartRequiredProvider struct{ *bindingLifecycleProvider }

func (p *restartRequiredProvider) StopSession(ctx context.Context, d contracts.Device) (contracts.NativeSessionStopResult, error) {
	result, err := p.Provider.StopSession(ctx, d)
	result.State = "restart_required"
	return result, err
}

func TestExecutorReplacementRetainsBindingUntilFreshSessionIsPublished(t *testing.T) {
	for _, held := range []bool{false, true} {
		name := "idle"
		if held {
			name = "owned"
		}
		t.Run(name, func(t *testing.T) {
			a, p, device := bindingLifecycleFixture(t)
			a.providers["android"] = &restartRequiredProvider{p}
			ctx := context.Background()
			prepared, err := a.Prepare(ctx, device, providers.Preparation{WorkspaceID: "w"})
			if err != nil {
				t.Fatal(err)
			}
			if held {
				if _, err = a.Acquire(ctx, "w", device, "restart-owner", "manual"); err != nil {
					t.Fatal(err)
				}
			}
			before := capturedDevice(t, a, ctx, device)
			fresh, err := a.ResetExecution(ctx, "w", before)
			if err != nil {
				t.Fatal("owned executor replacement failed", err)
			}
			if fresh.Fenced || fresh.ActiveInputID != "" || fresh.SessionID == "" || fresh.SessionID == before.SessionID || fresh.PreparationID == before.PreparationID || fresh.HoldID != before.HoldID {
				t.Fatal("fresh session was not published with the original owner", fresh)
			}
			var old contracts.PreparationRecord
			if _, err = a.Store.Get(ctx, "preparation", prepared.Device.PreparationID, &old); err != nil || old.State != "resources_closed" {
				t.Fatal("original executor was not closed", old, err)
			}
			var closure contracts.ResourceClosure
			if _, err = a.Store.Get(ctx, "closure", sessionResourceID(device, before.SessionID), &closure); err != nil || closure.Status != "closed" {
				t.Fatal("original session closure was not recorded", closure, err)
			}
			if len(p.closed) != 1 || p.closed[0] != before.PreparationID || len(p.Commands()) != 0 {
				t.Fatal("replacement repeated an input or closed the wrong source", p.closed, p.Commands())
			}
			if held {
				owner, err := a.Hold(ctx, before.HoldID, "w")
				if err != nil || owner.SessionID != fresh.SessionID {
					t.Fatal("owner retained the old session", owner, err)
				}
				if err = a.Release(ctx, "w", owner.HoldID); err != nil {
					t.Fatal(err)
				}
			}
			closed, err := a.ClosePreparationResources(ctx, "w", fresh.PreparationID)
			if err != nil || closed.State != "resources_closed" || !closed.KeepFenced || closed.CandidateDevice.Fenced {
				t.Fatal("published replacement failed to close", closed, err)
			}
			requireRetiredPreparation(t, capturedDevice(t, a, ctx, device))
			// Startup must reach the same conclusion from the closed producer
			// and published session, without repeating any platform cleanup.
			stale := fresh
			stale.HoldID, stale.Fenced = "", true
			if err = a.Store.Put(ctx, "device", device, "", stale); err != nil {
				t.Fatal(err)
			}
			if err = a.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			requireRetiredPreparation(t, capturedDevice(t, a, ctx, device))
			if len(p.closed) != 2 || len(p.Commands()) != 0 {
				t.Fatal("closed replacement was executed again", p.closed, p.Commands())
			}
		})
	}
}
