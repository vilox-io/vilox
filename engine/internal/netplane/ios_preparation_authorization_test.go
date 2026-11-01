package netplane

import (
	"errors"
	"testing"

	"dev.vilox/engine/internal/proxyroute/iospreparation"
)

func TestIOSPreparationBackgroundCloseNeedsHumanRestoreWithoutDispatch(t *testing.T) {
	n, session, preferences := iosPreparationNet(t, iospreparation.SystemWriterPreflight)
	// Only the OS preference transaction is isolated. The production consent
	// gate, journal, listener, resource publication and restoration all execute.
	preferences.requireSystem = true
	plan := iosPlan(t, n, session)
	applied, err := n.IOSPreparation.Apply(t.Context(), "w", plan.Plan.ID, iosAuth(plan))
	if err != nil || applied.State != "proxy_configured" || !applied.ProxyVerified || preferences.writeCount() != 1 {
		t.Fatal("exact human apply did not reach the original transaction", applied.State, err, preferences.writeCount())
	}
	before := applied
	blocked, err := n.IOSPreparation.Close(t.Context(), "w", plan.Plan.ID)
	if !errors.Is(err, iospreparation.ErrInteractiveRestoreRequired) || blocked.State != before.State || blocked.Operation != before.Operation || preferences.writeCount() != 1 {
		t.Fatal("background close dispatched or changed the original operation", blocked.State, err, preferences.writeCount())
	}
	if err = n.CloseSession(t.Context(), "w", session.SessionID); !errors.Is(err, iospreparation.ErrInteractiveRestoreRequired) || preferences.writeCount() != 1 {
		t.Fatal("session cleanup obtained a human restore grant", err, preferences.writeCount())
	}
	n.mu.Lock()
	live := listenerLive(n.listeners[session.SessionID])
	n.mu.Unlock()
	if !live {
		t.Fatal("unrestored host configuration lost its original listener")
	}
	restored, err := n.IOSPreparation.CloseInteractive(t.Context(), "w", plan.Plan.ID)
	if err != nil || restored.State != "closed" || restored.Plan.Hash != plan.Plan.Hash || preferences.writeCount() != 2 {
		t.Fatal("human close did not restore the selected original plan", restored.State, err, preferences.writeCount())
	}
	if _, err = n.IOSPreparation.CloseInteractive(t.Context(), "w", plan.Plan.ID); err != nil || preferences.writeCount() != 2 {
		t.Fatal("repeated known closure dispatched restoration again", err, preferences.writeCount())
	}
	if err = n.CloseSession(t.Context(), "w", session.SessionID); err != nil {
		t.Fatal("restored original resource still blocked listener cleanup", err)
	}
}
