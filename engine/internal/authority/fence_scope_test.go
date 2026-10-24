package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"testing"
)

func TestSessionStopCannotCrossWorkspaceOwnership(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	spy := &manualStopSpy{Provider: p}
	a.providers["android"] = spy
	a.Store.Put(ctx, "workspace", "other", "other", contracts.Workspace{WorkspaceID: "other", Apps: map[string]string{"android": "dev.vilox.fixture"}})
	if _, e := a.Stop(ctx, "other", capturedDevice(t, a, ctx, h.DeviceID)); e == nil {
		t.Fatal("foreign workspace stopped native session")
	}
	if spy.stops.Load() != 0 {
		t.Fatal("foreign stop reached SDK")
	}
	if _, e := a.Stop(ctx, "w", capturedDevice(t, a, ctx, h.DeviceID)); e != nil {
		t.Fatal("current workspace could not stop", e)
	}
}
