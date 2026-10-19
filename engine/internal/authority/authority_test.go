package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/providers/fake"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func setup(t *testing.T) (*Authority, *fake.Provider, contracts.Hold) {
	t.Helper()
	s, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	p, e := fake.New(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { p.Close() })
	priv := privacy.New(privacy.NewMemoryKeys())
	ev, e := evidence.New(s, priv)
	if e != nil {
		t.Fatal(e)
	}
	if e := s.Put(context.Background(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"fake": "dev.vilox.fixture"}, Policy: map[string]any{"secretRefs": []string{}}, Privacy: map[string]any{}}); e != nil {
		t.Fatal(e)
	}
	a := New(s, ev, priv, []providers.Provider{p})
	if _, e = a.List(context.Background(), true); e != nil {
		t.Fatal(e)
	}
	h, e := a.Acquire(context.Background(), "w", "fake-device", "owner", "manual")
	if e != nil {
		t.Fatal(e)
	}
	return a, p, h
}
func TestUnknownInputFencesAndAttestationCannotUnlock(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	obs, e := a.Observe(ctx, "w", h.HoldID)
	if e != nil {
		t.Fatal(e)
	}
	i, e := a.Input(ctx, "w", h.HoldID, "", "uncertain", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}, "fault": "disconnect"}, obs.ObsID)
	var typed *Error
	if !errors.As(e, &typed) || typed.Code != "INPUT_UNCERTAIN" || i.StudioState != "dispatching" {
		t.Fatal(i, e)
	}
	d, _ := a.Device(ctx, h.DeviceID)
	epoch := d.Epoch
	if _, e = a.Attest(ctx, "w", h.DeviceID, "person", "saw screen", []string{"observed"}); e != nil {
		t.Fatal(e)
	}
	if _, err := a.Input(ctx, "w", h.HoldID, "", "uncertain", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}, "fault": "disconnect"}, obs.ObsID); !errors.As(err, &typed) || typed.Code != "INPUT_UNCERTAIN" {
		t.Fatal("original ID query lost the uncertainty result", err)
	}
	d, _ = a.Device(ctx, h.DeviceID)
	if !d.Fenced || d.Epoch != epoch {
		t.Fatal(d)
	}
	_, e = a.Input(ctx, "w", h.HoldID, "", "later", "tap", map[string]any{"app": "dev.vilox.fixture"}, obs.ObsID)
	if !errors.As(e, &typed) || typed.Code != "INPUT_FENCED" || !typed.NotAdmitted {
		t.Fatal(e)
	}
	if e = a.Release(ctx, "w", h.HoldID); e == nil {
		t.Fatal("unsettled owner released")
	}
	if e = a.Stop(ctx, "w", h.DeviceID); e != nil {
		t.Fatal(e)
	}
	if e = a.Reconcile(ctx, "w", h.DeviceID); e == nil {
		t.Fatal("in-flight journal incorrectly cleared")
	}
}
func TestNativeDedupAndPayloadConflict(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	i, e := a.Input(ctx, "w", h.HoldID, "", "one", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if e != nil || i.Settlement != "settled_ok" {
		t.Fatal(e, i)
	}
	again, e := a.Input(ctx, "w", h.HoldID, "", "one", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if e != nil || again.Receipt.Seq != i.Receipt.Seq {
		t.Fatal(e)
	}
	if _, e = a.Input(ctx, "w", h.HoldID, "", "one", "launch", map[string]any{"app": "dev.vilox.fixture", "changed": true}, ""); e == nil {
		t.Fatal("reused payload accepted")
	}
	proof, e := p.Journal(ctx, contracts.Device{})
	if e != nil || len(proof.Entries) != 1 {
		t.Fatal(e, proof)
	}
	if _, e = a.Acquire(ctx, "other", "fake-device", "other", "run"); e == nil {
		t.Fatal("second owner admitted")
	}
}
func TestFenceLaneDoesNotWaitForNativeAndLateEvidenceIsAppendOnly(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	a.SetSettleTimeoutForTest(25 * time.Millisecond)
	done := make(chan contracts.NativeInput)
	go func() {
		i, _ := a.Input(ctx, "w", h.HoldID, "", "slow", "launch", map[string]any{"app": "dev.vilox.fixture", "delayMs": float64(150)}, "")
		done <- i
	}()
	time.Sleep(10 * time.Millisecond)
	start := time.Now()
	if e := a.Stop(ctx, "w", h.DeviceID); e != nil {
		t.Fatal(e)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("fence queued behind native")
	}
	input := <-done
	if input.Settlement != "unknown_maybe_dispatched" {
		t.Fatal(input)
	}
	old, _ := json.Marshal(input)
	if e := a.Store.Put(ctx, "sealed_history", "a", "w", input); e != nil {
		t.Fatal(e)
	}
	time.Sleep(170 * time.Millisecond)
	if e := a.Reconcile(ctx, "w", h.DeviceID); e != nil {
		t.Fatal(e)
	}
	var saved contracts.NativeInput
	a.Store.Get(ctx, "sealed_history", "a", &saved)
	b, _ := json.Marshal(saved)
	if string(b) != string(old) {
		t.Fatal("historical event rewritten")
	}
	var current contracts.NativeInput
	a.Store.Get(ctx, "input", "slow", &current)
	if current.Settlement != "settled_ok" || len(current.Reconciliations) != 1 {
		t.Fatal(current)
	}
	d, _ := a.Device(ctx, h.DeviceID)
	if d.Fenced || d.HoldID != "" {
		t.Fatal(d)
	}
}
func TestDiskFailureDoesNotDispatch(t *testing.T) {
	a, p, h := setup(t)
	a.Store.DB.Exec("PRAGMA query_only=ON")
	_, e := a.Input(context.Background(), "w", h.HoldID, "", "disk", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	if e == nil {
		t.Fatal("write failure ignored")
	}
	proof, e := p.Journal(context.Background(), contracts.Device{})
	if e != nil || len(proof.Entries) != 0 {
		t.Fatal("injected despite failed intent", e)
	}
	a.Store.DB.Exec("PRAGMA query_only=OFF")
	if _, e = a.Input(context.Background(), "w", h.HoldID, "", "after-disk", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); e == nil {
		t.Fatal("poisoned durability gate admitted input")
	}
}

func TestCentralPolicyRejectsUnauthorizedSecretBeforeResolution(t *testing.T) {
	a, _, h := setup(t)
	ctx := context.Background()
	if e := a.Privacy.Keys.Set("secret/forbidden", []byte("never-type-me")); e != nil {
		t.Fatal(e)
	}
	observation, e := a.Observe(ctx, "w", h.HoldID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = a.Input(ctx, "w", h.HoldID, "", "secret-input", "type", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "password"}, "text": map[string]any{"$secret": "keychain:vilox/forbidden"}}, observation.ObsID)
	if e == nil || e.Error() != "SECRET_REF_NOT_ALLOWED" {
		t.Fatal(e)
	}
	rows, _ := a.Store.List(ctx, "input", "w")
	if len(rows) != 0 {
		t.Fatal("secret was admitted before policy")
	}
}
func TestFailedFenceWritePoisonsAdmission(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	a.Store.DB.Exec("PRAGMA query_only=ON")
	if e := a.Stop(ctx, "w", h.DeviceID); e == nil {
		t.Fatal("fence write failure ignored")
	}
	a.Store.DB.Exec("PRAGMA query_only=OFF")
	if _, e := a.Input(ctx, "w", h.HoldID, "", "after-failed-stop", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); e == nil || e.Error() != "STUDIO_DURABILITY_UNAVAILABLE" {
		t.Fatal(e)
	}
	proof, e := p.Journal(ctx, contracts.Device{})
	if e != nil || len(proof.Entries) != 0 {
		t.Fatal("input dispatched after failed fence", e)
	}
}

func TestOldHostCaptureCannotBeUsedForInputAfterRestart(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", h.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	next := New(a.Store, a.Evidence, a.Privacy, []providers.Provider{p})
	_, err = next.Input(ctx, "w", h.HoldID, "", "stale-host-frame", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID)
	if err == nil || err.Error() != "STALE_OBSERVATION" {
		t.Fatal("old-host frame admitted", err)
	}
	proof, err := p.Journal(ctx, contracts.Device{})
	if err != nil || len(proof.Entries) != 0 {
		t.Fatal("stale-frame input dispatched", proof, err)
	}
}
