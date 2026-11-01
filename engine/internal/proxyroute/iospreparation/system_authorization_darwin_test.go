//go:build darwin

package iospreparation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRealComponentRejectsUnapprovedOrMismatchedSystemWriteBeforeAuthorization(t *testing.T) {
	c := Command{Executable: realComponent}
	before, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPlan(testRequest(t), snapshotFixture())
	if err != nil {
		t.Fatal(err)
	}
	r := Record{Plan: p}
	request, err := boundComponentSwap(withWriterTransaction(humanContext(t, r, SystemApply), p, SystemApply), Swap{Expected: p.Original, Changes: p.Changes})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"missing", "no-interaction", "wrong-hash", "wrong-binding", "wrong-operation", "different-service", "different-after", "different-before", "different-snapshot", "wrong-host"} {
		t.Run(kind, func(t *testing.T) {
			v := clone(request)
			var input any = v
			want := "IOS_PROXY_AUTHORIZATION_"
			switch kind {
			case "missing":
				input = v.Swap
			case "no-interaction":
				v.Authorization.AllowInteraction = false
				want = "IOS_PROXY_SYSTEM_AUTHORIZATION_REQUIRED"
			case "wrong-hash":
				v.Authorization.PlanHash = strings.Repeat("0", 64)
			case "wrong-binding":
				v.Authorization.BindingHash = strings.Repeat("0", 64)
			case "wrong-operation":
				v.Authorization.Operation = SystemRestore
			case "different-service":
				v.Changes[0].ServiceID = "neighbor"
			case "different-after":
				v.Changes[0].After = json.RawMessage(`{"HTTPPort":1111}`)
			case "different-before":
				v.Changes[0].BeforeEnabled = !v.Changes[0].BeforeEnabled
			case "different-snapshot":
				v.Expected.Services[0].Name = "changed"
			case "wrong-host":
				// The fake fixture host never matches the actual Mac. A fully
				// consistent payload still rejects before AuthorizationCreate.
				want = "IOS_PROXY_AUTHORIZATION_HOST_MISMATCH"
			}
			if kind != "missing" {
				input = v
			}
			var got SwapReceipt
			invokeComponent(t, "swap", "", input, &got)
			if got.Outcome != "rejected" || !strings.HasPrefix(got.Code, want) {
				t.Fatal("unsafe or uncertain rejection", got)
			}
			t.Log("production component rejected before OS authorization:", kind, got.Code)
		})
	}
	after, err := c.Read(ctx)
	if err != nil || !frozenEqual(before, after) {
		t.Fatal("rejection tests changed actual Mac preferences", err)
	}
	if dir := os.Getenv("IOS_PREPARATION_EVIDENCE"); dir != "" {
		b, _ := json.MarshalIndent(map[string]any{"before": before, "after": after, "systemAuthorizationRequested": false, "systemWriteExecuted": false}, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, "authorization-rejection-system-readback.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// The actual Swift component validates the same transaction envelope; its
// private plist endpoint injects OS statuses without invoking Security Server.
type authorizedFixture struct {
	fixtureCommand
	status int32
}

func (*authorizedFixture) SystemAuthorizationRequired() bool { return true }
func (p *authorizedFixture) Swap(ctx context.Context, swap Swap) (r SwapReceipt, err error) {
	request, err := boundComponentSwap(ctx, swap)
	if err != nil {
		return r, err
	}
	input := struct {
		componentSwapRequest
		Status int32 `json:"fixtureAuthorizationStatus"`
	}{request, p.status}
	err = p.Command.invoke(ctx, "swap", input, &r)
	return
}

func TestRealComponentPrivateAuthorizationCancellationDenialAndOriginalReceipt(t *testing.T) {
	for _, status := range []struct {
		name string
		code int32
	}{
		{"CANCELLED", -60006}, {"DENIED", -60005}, {"INTERACTION_NOT_ALLOWED", -60007},
	} {
		t.Run(status.name, func(t *testing.T) {
			c, prefs, log := realFixture(t)
			p := &authorizedFixture{fixtureCommand: c, status: status.code}
			m, err := New(filepath.Join(t.TempDir(), "host-lease"), p, hooks())
			if err != nil {
				t.Fatal(err)
			}
			r := plan(t, m, testRequest(t))
			approved := humanContext(t, r, SystemApply)
			got, err := m.Apply(approved, r.Plan.ID, auth(r))
			if err == nil || errors.Is(err, ErrUnknown) || got.State != "rejected" || got.ErrorCode != "IOS_PROXY_AUTHORIZATION_"+status.name {
				t.Fatal(got, err)
			}
			requirePrivateFixtureReopens(t, prefs, r.Plan.Original)
			p.status = 0
			if got, err = m.Apply(approved, r.Plan.ID, auth(r)); err != nil || got.State != "rejected" || got.ErrorCode != "IOS_PROXY_AUTHORIZATION_"+status.name {
				t.Fatal("original cancellation changed or reauthorized", got, err)
			}
			calls, _ := os.ReadFile(log)
			if strings.Count(string(calls), "swap\n") != 1 {
				t.Fatal("old ID reauthorized", string(calls))
			}
		})
	}
}

func TestRealComponentPrivateHumanRestoreAndBackgroundReadOnly(t *testing.T) {
	c, prefs, log := realFixture(t)
	p := &authorizedFixture{fixtureCommand: c}
	root := filepath.Join(t.TempDir(), "host-lease")
	m, err := New(root, p, hooks())
	if err != nil {
		t.Fatal(err)
	}
	r := plan(t, m, testRequest(t))
	if _, err = m.Apply(humanContext(t, r, SystemApply), r.Plan.ID, auth(r)); err != nil {
		t.Fatal(err)
	}
	restarted, _ := New(root, p, hooks())
	if got, err := restarted.Close(ctx, r.Plan.ID); !errors.Is(err, ErrInteractiveRestoreRequired) || got.State != "proxy_configured" {
		t.Fatal(got, err)
	}
	p.status = -60006
	grant := humanContext(t, r, SystemRestore)
	got, err := restarted.Close(grant, r.Plan.ID)
	if err == nil || errors.Is(err, ErrUnknown) || got.State != "restore_rejected" || got.ErrorCode != "IOS_PROXY_AUTHORIZATION_CANCELLED" {
		t.Fatal(got, err)
	}
	p.status = 0
	if got, err = restarted.Close(grant, r.Plan.ID); err == nil || errors.Is(err, ErrUnknown) || got.State != "restore_rejected" || got.ErrorCode != "IOS_PROXY_AUTHORIZATION_CANCELLED" {
		t.Fatal("restore cancellation became uncertain or replayed", got, err)
	}
	calls, _ := os.ReadFile(log)
	if strings.Count(string(calls), "swap\n") != 2 {
		t.Fatal("background or rejected restore was dispatched", string(calls))
	}
	// Readback can close a separately restored original without requesting UI.
	invokeComponent(t, "fixture-init", prefs, r.Plan.Original, nil)
	requirePrivateFixtureReopens(t, prefs, r.Plan.Original)
	if got, err = restarted.Close(ctx, r.Plan.ID); err != nil || !got.RestoreVerified {
		t.Fatal(got, err)
	}
	// A distinct plan exercises the actual reverse-envelope transaction too.
	r2 := plan(t, restarted, testRequest(t))
	if _, err = restarted.Apply(humanContext(t, r2, SystemApply), r2.Plan.ID, auth(r2)); err != nil {
		t.Fatal(err)
	}
	if got, err = restarted.Close(humanContext(t, r2, SystemRestore), r2.Plan.ID); err != nil || !got.RestoreVerified {
		t.Fatal(got, err)
	}
	requirePrivateFixtureReopens(t, prefs, r2.Plan.Original)
}
