package authority

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	testdevice "dev.vilox/engine/internal/testsupport/device"
)

func TestAuthorScrollUsesOneDeviceLifecycleWithoutHostPolling(t *testing.T) {
	for _, mode := range []string{"revealed", "already-visible", "already-visible-in-explicit-container", "zero", "unlimited", "unknown", "rejected"} {
		t.Run(mode, func(t *testing.T) {
			var captured atomic.Pointer[contracts.NativeActRequest]
			a, p, h := rawActFixture(t, func(w http.ResponseWriter, _ *http.Request, q contracts.NativeActRequest) {
				captured.Store(&q)
				effect, failure := "applied", ""
				switch mode {
				case "already-visible", "already-visible-in-explicit-container":
					effect = "not_applied"
				case "zero":
					effect, failure = "not_applied", "SCROLL_EXHAUSTED"
				case "unknown":
					effect, failure = "unknown", "INJECTION_UNCONFIRMED"
				case "rejected":
					effect, failure = "not_applied", "AMBIGUOUS"
				}
				_ = json.NewEncoder(w).Encode(rawActReply(q, effect, failure))
			})
			read := &compoundProvider{Provider: p.Provider.(*testdevice.Provider)}
			read.fullRead = func(context.Context, int, *providers.RawObservation) error {
				t.Error("scroll performed host capture")
				return nil
			}
			p.Provider = read
			request := contracts.NativeScrollRequest{OperationID: "scroll", Selector: map[string]any{"id": "target"}, App: inputScopePrimary, TimeoutMs: 30000, Direction: "left"}
			if mode != "already-visible" {
				request.Container = map[string]any{"id": "list"}
			}
			if mode == "already-visible-in-explicit-container" {
				request.Container = map[string]any{"id": "list", "scrollable": false}
			}
			if mode == "zero" {
				zero := int64(0)
				request.MaxSwipes = &zero
			}
			if mode == "revealed" {
				two := int64(2)
				request.MaxSwipes = &two
				request.Verify = contracts.NativeActVerify{Kind: "appears", Selector: map[string]any{"id": "target"}}
			}
			result, err := a.ScrollNative(context.Background(), "w", h.HoldID, "", request)
			want := map[string]string{"revealed": "succeeded", "already-visible": "noop", "already-visible-in-explicit-container": "noop", "zero": "failed", "unlimited": "succeeded", "unknown": "interrupted", "rejected": "failed"}[mode]
			requireNativeOutcome(t, result, err, want)
			q := captured.Load()
			if q == nil || q.Action.Kind != "scrollUntil" || q.Action.Direction != "left" || !reflect.DeepEqual(q.Action.Until, request.Selector) || (request.MaxSwipes != nil && q.Action.MaxSwipes != *request.MaxSwipes) || p.requests.Load() != 1 || p.contexts.Load() != 0 || len(result.InputRefs) != 1 || len(result.ObservationRefs) != 0 || read.full.Load() != 0 || read.candidates.Load() != 0 {
				t.Fatal(result, q)
			}
			wire := *p.wire.Load()
			act := wire["action"].(map[string]any)
			_, hasCount := act["maxSwipes"]
			if hasCount != (request.MaxSwipes != nil) {
				t.Fatal("host invented or omitted swipe limit", act)
			}
			if request.Container == nil {
				if q.Target.Selector != nil {
					t.Fatal("implicit container invented by host", q)
				}
			} else {
				if !reflect.DeepEqual(q.Target.Selector, request.Container) {
					t.Fatal("explicit gesture scope was strengthened by the host", q.Target)
				}
			}
			again, err := a.ScrollNative(context.Background(), "w", h.HoldID, "", request)
			if err != nil || !reflect.DeepEqual(again, result) || p.requests.Load() != 1 {
				t.Fatal("scroll query resumed its lifecycle", again, err)
			}
		})
	}
}

func TestAuthorCollectionRetainsReadsAndUsesActForEveryPhysicalSwipe(t *testing.T) {
	var page atomic.Int32
	var captured atomic.Pointer[contracts.NativeActRequest]
	a, p, h := rawActFixture(t, func(w http.ResponseWriter, r *http.Request, q contracts.NativeActRequest) {
		captured.Store(&q)
		page.Add(1)
		rawActApplied(w, r, q)
	})
	read := &compoundProvider{Provider: p.Provider.(*testdevice.Provider)}
	tree := func() []contracts.UINode {
		if page.Load() == 0 {
			return nativeList([]string{"a", "b"}, true, false, false)
		}
		return nativeList([]string{"b", "c"}, false, true, false)
	}
	read.candidate = func(_ context.Context, _ int, c *contracts.NativeCandidate) error { c.Tree = tree(); return nil }
	read.capture = func(_ int, c *providers.RawObservation) { c.Tree = tree() }
	p.Provider = read
	request := collectRequest("http-collection")
	request.App = inputScopePrimary
	result, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
	requireNativeOutcome(t, result, err, "succeeded")
	q := captured.Load()
	if q == nil || q.Action.Kind != "swipe" || q.Action.Direction != "up" || len(q.Target.Point) != 0 || q.App != request.App || p.requests.Load() != 1 || len(result.InputRefs) != 1 || len(result.ObservationRefs) != 2 || result.Collect.Coverage != "complete" || !reflect.DeepEqual(rowKeys(result.Collect.Rows), []string{"a", "b", "c"}) {
		t.Fatal(result, q)
	}
	expected := map[string]any{"kind": "and", "locators": []any{request.Container, map[string]any{"scrollable": true}}}
	if !reflect.DeepEqual(q.Target.Selector, expected) {
		t.Fatal(q.Target)
	}
	again, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
	if err != nil || !reflect.DeepEqual(result, again) || p.requests.Load() != 1 || read.full.Load() != 2 {
		t.Fatal(again, err)
	}
}

func TestAuthorCollectionRejectsExplicitAppBeforeRetainingForeignRows(t *testing.T) {
	a, p, h, _ := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList([]string{"private"}, true, true, false) }})
	request := collectRequest("wrong-app")
	request.App = "another.allowed.app"
	result, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
	requireNativeOutcome(t, result, err, "partial")
	if result.Code != "APP_CONTEXT_MISMATCH" || len(result.Collect.Rows) != 0 || len(p.inputs()) != 0 {
		t.Fatal(result)
	}
}

func TestActLifecycleDeadlineIncludesWaitingForAuthorityFactsLane(t *testing.T) {
	for _, author := range []bool{false, true} {
		t.Run(map[bool]string{false: "raw", true: "author"}[author], func(t *testing.T) {
			a, p, h := rawActFixture(t, rawActApplied)
			lane := a.lane(h.DeviceID)
			lane.Lock()
			defer lane.Unlock()
			done := make(chan error, 1)
			go func() {
				if author {
					request := tapRequest("queued")
					request.App = inputScopePrimary
					request.TimeoutMs = 50
					_, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
					done <- err
				} else {
					_, err := a.Input(context.Background(), "w", h.HoldID, "", "queued", "act", rawActParams(50), "")
					done <- err
				}
			}()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("explicit action deadline did not end facts-lane waiting")
			}
			if p.requests.Load() != 0 || p.dispatches.Load() != 0 {
				t.Fatal("expired lane request reached a producer")
			}
		})
	}
}
