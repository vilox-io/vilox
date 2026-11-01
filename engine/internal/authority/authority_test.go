package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	testdevice "dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func setup(t testing.TB) (*Authority, *testdevice.Provider, contracts.Hold) {
	t.Helper()
	s, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	p, e := testdevice.New(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { p.Close() })
	ev, e := evidence.New(s)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Put(context.Background(), "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}, Evidence: map[string]any{}}); e != nil {
		t.Fatal(e)
	}
	a := New(s, ev, []providers.Provider{p})
	if _, e = a.List(context.Background(), true); e != nil {
		t.Fatal(e)
	}
	if e = a.ProbeControls(context.Background()); e != nil {
		t.Fatal(e)
	}
	h, e := a.Acquire(context.Background(), "w", "fake-device", "owner", "manual")
	if e != nil {
		t.Fatal(e)
	}
	return a, p, h
}
func capturedDevice(t *testing.T, a *Authority, ctx context.Context, id string) contracts.Device {
	t.Helper()
	d, e := a.Device(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func TestNativeTraceQueriesDoNotReplayAndRejectPayloadConflicts(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	params := map[string]any{"app": "dev.vilox.fixture"}
	first, e := a.Input(ctx, "w", h.HoldID, "", "one", "launch", params, "")
	if e != nil || first.Settlement != "settled_ok" {
		t.Fatal(first, e)
	}
	again, e := a.Input(ctx, "w", h.HoldID, "", "one", "launch", params, "")
	if e != nil || !reflect.DeepEqual(again.Execution, first.Execution) {
		t.Fatal(again, e)
	}
	if len(p.Commands()) != 1 {
		t.Fatal("query resent native RPC")
	}
	if _, e = a.Input(ctx, "w", h.HoldID, "", "one", "launch", map[string]any{"app": "dev.vilox.fixture", "changed": true}, ""); e == nil {
		t.Fatal("payload conflict accepted")
	}
	if _, e = a.Acquire(ctx, "other", h.DeviceID, "another", "run"); e == nil {
		t.Fatal("second owner acquired device")
	}
}
func TestLostWrittenResponseIsInterruptedAndNeverQueriedFromTheExecutor(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	p.SetInputFault("lost", "disconnect")
	params := map[string]any{"app": "dev.vilox.fixture"}
	input, e := a.Input(ctx, "w", h.HoldID, "", "lost", "launch", params, "")
	var typed *Error
	if !errors.As(e, &typed) || typed.Code != "NATIVE_EXECUTION_INTERRUPTED" || input.Settlement != "interrupted" {
		t.Fatal(input, e)
	}
	original, _ := json.Marshal(input)
	for range 3 {
		again, _ := a.Input(ctx, "w", h.HoldID, "", "lost", "launch", params, "")
		raw, _ := json.Marshal(again)
		if string(raw) != string(original) {
			t.Fatal("query rewrote interrupted trace")
		}
	}
	if len(p.Commands()) != 1 {
		t.Fatal("lost response replayed", p.Commands())
	}
	if e = a.Release(ctx, "w", h.HoldID); e == nil {
		t.Fatal("unclosed execution session released")
	}
	if _, e = a.Input(ctx, "w", h.HoldID, "", "later", "launch", params, ""); e == nil {
		t.Fatal("interrupted session accepted new work")
	}
}
func TestDiskFailureDoesNotDispatch(t *testing.T) {
	a, p, h := setup(t)
	a.Store.DB.Exec("PRAGMA query_only=ON")
	defer a.Store.DB.Exec("PRAGMA query_only=OFF")
	if _, e := a.Input(context.Background(), "w", h.HoldID, "", "disk", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); e == nil {
		t.Fatal("write failure ignored")
	}
	if len(p.Commands()) != 0 {
		t.Fatal("dispatched without durable host intent")
	}
}

func TestMissingExecutionProviderRejectsBeforePublishingInput(t *testing.T) {
	a, p, hold := setup(t)
	delete(a.providers, "android")
	input, err := a.Input(context.Background(), "w", hold.HoldID, "", "missing-provider", "launch", map[string]any{"app": "dev.vilox.fixture"}, "")
	var rejection *Error
	if !errors.As(err, &rejection) || !rejection.NotAdmitted || rejection.Settlement != "not_sent" || input.InputID != "" {
		t.Fatal("an unavailable dispatcher was recorded as an uncertain effect", input, err)
	}
	var saved contracts.NativeInput
	if _, err = a.Store.Get(context.Background(), "input", "missing-provider", &saved); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(saved, err)
	}
	d := capturedDevice(t, a, context.Background(), hold.DeviceID)
	if d.Fenced || d.ActiveInputID != "" || len(p.Commands()) != 0 {
		t.Fatal("missing provider changed native execution", d)
	}
}
func TestFailedStopWritePoisonsAdmission(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	a.Store.DB.Exec("PRAGMA query_only=ON")
	_, e := a.Stop(ctx, "w", capturedDevice(t, a, ctx, h.DeviceID))
	a.Store.DB.Exec("PRAGMA query_only=OFF")
	if e == nil {
		t.Fatal("failed stop persistence ignored")
	}
	if _, e = a.Input(ctx, "w", h.HoldID, "", "later", "launch", map[string]any{"app": "dev.vilox.fixture"}, ""); e == nil {
		t.Fatal("admission survived failed stop persistence")
	}
	if len(p.Commands()) != 0 {
		t.Fatal("input dispatched after failed stop persistence")
	}
}
func TestOldHostCaptureCannotBeUsedForInputAfterRestart(t *testing.T) {
	a, p, h := setup(t)
	ctx := context.Background()
	obs, e := a.Observe(ctx, "w", h.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
	if e != nil {
		t.Fatal(e)
	}
	next := New(a.Store, a.Evidence, []providers.Provider{p})
	if _, e = next.Input(ctx, "w", h.HoldID, "", "stale", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, obs.ObsID); e == nil {
		t.Fatal("old host frame admitted")
	}
	if len(p.Commands()) != 0 {
		t.Fatal("stale capture dispatched an input")
	}
}
