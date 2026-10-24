package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

type manualStopSpy struct {
	providers.Provider
	statuses, stops  atomic.Int32
	entered, release chan struct{}
}

func (p *manualStopSpy) SessionStatus(ctx context.Context, d contracts.Device) (contracts.NativeExecutionStatus, error) {
	p.statuses.Add(1)
	return p.Provider.SessionStatus(ctx, d)
}
func (p *manualStopSpy) StopSession(ctx context.Context, d contracts.Device) (contracts.NativeSessionStopResult, error) {
	first := p.stops.Add(1) == 1
	result, e := p.Provider.StopSession(ctx, d)
	if first && p.entered != nil {
		close(p.entered)
		select {
		case <-p.release:
		case <-ctx.Done():
			return contracts.NativeSessionStopResult{}, ctx.Err()
		}
	}
	return result, e
}
func waitRecoveryBoundary(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("controlled native boundary not entered")
	}
}
func TestDelayedManualStopCannotTouchNewManualOrRunOwner(t *testing.T) {
	for _, kind := range []string{"manual", "run"} {
		t.Run(kind, func(t *testing.T) {
			a, p, old := setup(t)
			ctx := context.Background()
			if e := a.Release(ctx, "w", old.HoldID); e != nil {
				t.Fatal(e)
			}
			if _, e := a.Acquire(ctx, "w", old.DeviceID, "new-owner", kind); e != nil {
				t.Fatal(e)
			}
			spy := &manualStopSpy{Provider: p}
			a.providers["android"] = spy
			before, _ := json.Marshal(capturedDevice(t, a, ctx, old.DeviceID))
			if e := a.StopManual(ctx, "w", old.DeviceID, old.HoldID, old.PrincipalID); e == nil {
				t.Fatal("delayed owner accepted")
			}
			after, _ := json.Marshal(capturedDevice(t, a, ctx, old.DeviceID))
			if string(before) != string(after) || spy.stops.Load() != 0 || spy.statuses.Load() != 0 {
				t.Fatal("denied stop changed current owner")
			}
		})
	}
}
func TestManualStopRejectsForeignPrincipalWorkspaceAndRunKind(t *testing.T) {
	for _, field := range []string{"principal", "workspace", "run"} {
		t.Run(field, func(t *testing.T) {
			a, p, h := setup(t)
			ctx := context.Background()
			principal, workspace := h.PrincipalID, "w"
			switch field {
			case "principal":
				principal = "foreign"
			case "workspace":
				workspace = "foreign"
			case "run":
				h.OwnerKind = "run"
				a.Store.Put(ctx, "hold", h.HoldID, "w", h)
			}
			spy := &manualStopSpy{Provider: p}
			a.providers["android"] = spy
			if e := a.StopManual(ctx, workspace, h.DeviceID, h.HoldID, principal); e == nil {
				t.Fatal("foreign stop accepted")
			}
			if spy.stops.Load() != 0 || spy.statuses.Load() != 0 {
				t.Fatal("denied request reached native session")
			}
		})
	}
}
