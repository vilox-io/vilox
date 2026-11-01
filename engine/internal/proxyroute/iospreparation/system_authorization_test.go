package iospreparation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The system-required adapter exercises the real Manager and durable journal;
// its underlying preferences are isolated test data, not macOS settings.
type requiredPreferences struct {
	*memoryPlatform
	requests []componentSwapRequest
}

func (*requiredPreferences) SystemAuthorizationRequired() bool { return true }
func (p *requiredPreferences) Swap(ctx context.Context, s Swap) (SwapReceipt, error) {
	request, err := boundComponentSwap(ctx, s)
	if err != nil {
		return SwapReceipt{}, err
	}
	p.requests = append(p.requests, request)
	return p.memoryPlatform.Swap(ctx, s)
}

func requiredFixture(t *testing.T) (*Manager, *requiredPreferences, Request) {
	t.Helper()
	p := &requiredPreferences{memoryPlatform: &memoryPlatform{s: snapshotFixture()}}
	m, err := New(filepath.Join(t.TempDir(), "shared-host"), p, hooks())
	if err != nil {
		t.Fatal(err)
	}
	return m, p, testRequest(t)
}

func humanContext(t *testing.T, r Record, op SystemOperation) context.Context {
	t.Helper()
	c, err := WithHumanSystemAuthorization(ctx, r.Plan, auth(r), op)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestHumanAuthorizationPinsOriginalPlanBindingServicesAndOperation(t *testing.T) {
	m, _, req := requiredFixture(t)
	r := plan(t, m, req)
	for _, kind := range []string{"hash", "binding", "services", "shared", "operation", "changed-plan", "forged-binding"} {
		t.Run(kind, func(t *testing.T) {
			p, a, op := clone(r.Plan), auth(r), SystemApply
			switch kind {
			case "hash":
				a.PlanHash = "different"
			case "binding":
				a.BindingHash = "different"
			case "services":
				a.ServiceIDs = []string{"neighbor"}
			case "shared":
				a.SharedHostApproved = false
			case "operation":
				op = "background"
			case "changed-plan":
				p.Binding.SessionID = "neighbor"
			case "forged-binding":
				p.BindingHash = "forged"
				p.Hash = PlanHash(p)
				a.PlanHash, a.BindingHash = p.Hash, p.BindingHash
			}
			if _, err := WithHumanSystemAuthorization(ctx, p, a, op); !errors.Is(err, ErrAuthorization) {
				t.Fatal("accepted authorization mismatch", err)
			}
		})
	}
	c := humanContext(t, r, SystemApply)
	if err := SystemWriterPreflight(c, r.Plan); err != nil {
		t.Fatal(err)
	}
	if err := SystemWriterPreflight(withWriterTransaction(c, r.Plan, SystemRestore), r.Plan); !errors.Is(err, ErrInteractiveRestoreRequired) {
		t.Fatal("apply consent authorized restore", err)
	}
	r2 := plan(t, m, req)
	if err := SystemWriterPreflight(c, r2.Plan); !errors.Is(err, ErrSystemAuthorizationRequired) {
		t.Fatal("consent crossed plan", err)
	}
}

func TestSystemApplyRequiresHumanBeforeClaimAndKeepsJournalUnchanged(t *testing.T) {
	m, p, req := requiredFixture(t)
	r := plan(t, m, req)
	claimed, published := 0, 0
	m.hooks.Claim = func(context.Context, Record) error { claimed++; return nil }
	m.hooks.Publish = func(context.Context, Record) error { published++; return nil }
	path := journalPath(m.root, r.Plan.Original.HostID)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.Apply(ctx, r.Plan.ID, auth(r)); !errors.Is(err, ErrSystemAuthorizationRequired) || got.State != "planned" {
		t.Fatal(got, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) || claimed != 0 || published != 0 || p.writes != 0 {
		t.Fatal("unapproved apply changed a resource", err, claimed, published, p.writes)
	}
	configured, err := m.Apply(humanContext(t, r, SystemApply), r.Plan.ID, auth(r))
	if err != nil || !configured.ProxyVerified || p.writes != 1 || claimed != 1 {
		t.Fatal(configured, err)
	}
	actual := p.requests[0]
	if !actual.Authorization.AllowInteraction || actual.Authorization.Operation != SystemApply || actual.Authorization.PlanHash != r.Plan.Hash || actual.Authorization.BindingHash != r.Plan.BindingHash || !reflect.DeepEqual(actual.Changes, r.Plan.Changes) {
		t.Fatal("component request lost exact actual journal transaction", actual)
	}
}

func TestBackgroundRestoreNeverEntersSystemWriterAndHumanRestoresExactOriginal(t *testing.T) {
	m, p, req := requiredFixture(t)
	r := plan(t, m, req)
	apply := humanContext(t, r, SystemApply)
	if _, err := m.Apply(apply, r.Plan.ID, auth(r)); err != nil {
		t.Fatal(err)
	}
	beforeRestore := 0
	m.hooks.BeforeRestore = func(context.Context, Plan) error { beforeRestore++; return nil }
	path := journalPath(m.root, r.Plan.Original.HostID)
	before, _ := os.ReadFile(path)
	for _, c := range []context.Context{ctx, apply} {
		got, err := m.Close(c, r.Plan.ID)
		if !errors.Is(err, ErrInteractiveRestoreRequired) || got.State != "proxy_configured" || got.Operation != "apply" {
			t.Fatal("background or apply grant entered restore", got, err)
		}
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || p.writes != 1 || beforeRestore != 0 {
		t.Fatal("background restore dispatched or changed journal", p.writes, beforeRestore)
	}
	// A new Manager/Engine cannot retire the original lease or prompt cleanup.
	restarted, err := New(m.root, p, hooks())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := restarted.Close(ctx, r.Plan.ID); !errors.Is(err, ErrInteractiveRestoreRequired) || got.State != "proxy_configured" || p.writes != 1 {
		t.Fatal(got, err)
	}
	closed, err := restarted.Close(humanContext(t, r, SystemRestore), r.Plan.ID)
	if err != nil || !closed.RestoreVerified || p.writes != 2 || !frozenEqual(p.s, r.Plan.Original) {
		t.Fatal(closed, err)
	}
	actual := p.requests[1]
	want := r.Plan.Changes[0]
	if actual.Authorization.Operation != SystemRestore || !actual.Authorization.AllowInteraction || actual.Changes[0].ServiceID != want.ServiceID || !equalJSON(actual.Changes[0].After, want.Before) || !equalJSON(actual.Changes[0].Before, want.After) {
		t.Fatal("restoration was not bound to inverse original transaction", actual)
	}
}

func TestSystemRejectionsRemainKnownAndOriginalIDNeverReauthorizes(t *testing.T) {
	for _, code := range []string{"IOS_PROXY_AUTHORIZATION_CANCELLED", "IOS_PROXY_AUTHORIZATION_DENIED", "SC_PREFERENCES_LOCK_1003"} {
		t.Run(code, func(t *testing.T) {
			m, p, req := requiredFixture(t)
			r := plan(t, m, req)
			p.receipt = &SwapReceipt{Outcome: "rejected", Code: code}
			c := humanContext(t, r, SystemApply)
			got, err := m.Apply(c, r.Plan.ID, auth(r))
			if err == nil || errors.Is(err, ErrUnknown) || got.State != "rejected" || got.ErrorCode != code || !frozenEqual(p.s, r.Plan.Original) {
				t.Fatal(got, err)
			}
			p.receipt = nil
			for i := 0; i < 2; i++ {
				got, err = m.Apply(c, r.Plan.ID, auth(r))
				if err != nil || got.State != "rejected" || got.ErrorCode != code || p.writes != 1 {
					t.Fatal("original rejected ID authorized again", got, err, p.writes)
				}
			}
			// Known no effect releases the host lease; a distinct reviewed plan
			// and fresh exact consent can be admitted without altering history.
			r2 := plan(t, m, req)
			if _, err = m.Apply(c, r2.Plan.ID, auth(r2)); !errors.Is(err, ErrSystemAuthorizationRequired) || p.writes != 1 {
				t.Fatal("old grant authorized a new plan", err)
			}
			if _, err = m.Apply(humanContext(t, r2, SystemApply), r2.Plan.ID, auth(r2)); err != nil || p.writes != 2 {
				t.Fatal("new exact plan blocked after known rejection", err)
			}
		})
	}
}

func TestRejectedRestoreRetainsReceiptAndLeaseWithoutReauthorization(t *testing.T) {
	m, p, req := requiredFixture(t)
	r := plan(t, m, req)
	if _, err := m.Apply(humanContext(t, r, SystemApply), r.Plan.ID, auth(r)); err != nil {
		t.Fatal(err)
	}
	p.receipt = &SwapReceipt{Outcome: "rejected", Code: "IOS_PROXY_AUTHORIZATION_CANCELLED"}
	restore := humanContext(t, r, SystemRestore)
	got, err := m.Close(restore, r.Plan.ID)
	if err == nil || errors.Is(err, ErrUnknown) || got.State != "restore_rejected" || got.ErrorCode != p.receipt.Code {
		t.Fatal(got, err)
	}
	p.receipt = nil
	for _, c := range []context.Context{ctx, restore} {
		got, err = m.Close(c, r.Plan.ID)
		if err == nil || errors.Is(err, ErrUnknown) || got.State != "restore_rejected" || got.ErrorCode != "IOS_PROXY_AUTHORIZATION_CANCELLED" || p.writes != 2 {
			t.Fatal("original restore receipt lost or dispatched again", got, err, p.writes)
		}
	}
	j, err := readJournal(journalPath(m.root, r.Plan.Original.HostID))
	if err != nil || j.Active[resourceKey(r.Plan)] != r.Plan.ID {
		t.Fatal("cancelled restore dropped original host lease", j, err)
	}
	// Separate operator action can restore the original settings; reconciliation
	// is then read-only and needs no fresh authorization prompt.
	p.s = clone(r.Plan.Original)
	got, err = m.Close(ctx, r.Plan.ID)
	if err != nil || !got.RestoreVerified || p.writes != 2 {
		t.Fatal(got, err)
	}
}

func TestUnknownSystemDispatchNeverReauthorizesAfterRestart(t *testing.T) {
	m, p, req := requiredFixture(t)
	r := plan(t, m, req)
	p.receipt = &SwapReceipt{Outcome: "unknown", Code: "SC_COMMIT_LOST_RECEIPT"}
	c := humanContext(t, r, SystemApply)
	if got, err := m.Apply(c, r.Plan.ID, auth(r)); !errors.Is(err, ErrUnknown) || got.State != "unresolved" {
		t.Fatal(got, err)
	}
	restarted, _ := New(m.root, p, hooks())
	if got, err := restarted.Apply(c, r.Plan.ID, auth(r)); err != nil || got.State != "unresolved" || p.writes != 1 {
		t.Fatal(got, err, p.writes)
	}
}
