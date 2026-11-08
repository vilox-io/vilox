package authority

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

func TestNativeValueFieldPlanIncludesEverySelectorBranchAndOnlyRequestedProperties(t *testing.T) {
	a, _, hold := compoundFixture(t)
	scope, err := a.nativeScope(context.Background(), "w", hold.HoldID, "")
	if err != nil {
		t.Fatal(err)
	}
	query := map[string]any{"kind": "filter", "locator": map[string]any{"id": "login"},
		"hasNot": map[string]any{"visible": false}, "hasNotText": "old content"}
	plan, err := scope.readiness([]any{query}, "focused")
	want := []string{"bounds", "class", "enabled", "focused", "id", "text", "visible"}
	if err != nil || !reflect.DeepEqual(plan.readFields, want) {
		t.Fatal("negative selector dependencies were lost or unrelated fields requested", plan.readFields, err)
	}
	count, err := scope.readiness([]any{map[string]any{"id": "login"}}, "count")
	if err != nil || !reflect.DeepEqual(count.readFields, []string{"bounds", "class", "enabled", "id"}) {
		t.Fatal("count requested unrelated values or a nonexistent node attribute", count.readFields, err)
	}
}

func TestNativeValueReadRequestsOnlyItsRequiredAuxiliaryMetadata(t *testing.T) {
	for _, property := range []string{"text", "count", "enabled", "focused", "bounds", "keyboardVisible"} {
		t.Run(property, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			useIOSReadiness(t, a, p, hold)
			var plan providers.CaptureOptions
			p.candidateOptions = func(options providers.CaptureOptions) { plan = options }
			p.candidate = func(_ context.Context, _ int, state *contracts.NativeCandidate) error {
				state.Tree[0].Focused = boolRef(true)
				return nil
			}
			request := contracts.NativeReadRequest{Property: property, Selector: map[string]any{"id": "login"}}
			if property == "keyboardVisible" {
				request.Selector = nil
			}
			result, release, err := a.ReadNative(context.Background(), "w", hold.HoldID, "", request)
			if release != nil {
				defer release()
			}
			if err != nil || !result.Available || plan.Keyboard != (property == "keyboardVisible") || plan.NeedsVisibility() != (property == "keyboardVisible") || p.candidates.Load() != 1 || p.full.Load() != 0 || len(p.inputs()) != 0 {
				t.Fatal(result, plan, p.candidates.Load(), p.full.Load(), err)
			}
		})
	}
}

func TestValueReadRetainsVisibilityUsedByItsSelector(t *testing.T) {
	a, p, hold := compoundFixture(t)
	useIOSReadiness(t, a, p, hold)
	var plan providers.CaptureOptions
	p.candidateOptions = func(options providers.CaptureOptions) { plan = options }
	result, release, err := a.ReadNative(context.Background(), "w", hold.HoldID, "", contracts.NativeReadRequest{
		Property: "text", Selector: map[string]any{"id": "login", "visible": true},
	})
	if release != nil {
		defer release()
	}
	if err != nil || !result.Available || !plan.NeedsVisibility() || plan.Keyboard {
		t.Fatal("selector dependency omitted its required visibility", result, plan, err)
	}
}

func TestNativeReadUsesOneSemanticReadAndPreservesExactValueEvidence(t *testing.T) {
	for _, value := range []string{"", "9007199254740993", strings.Repeat("字🙂", 300)} {
		a, p, hold := compoundFixture(t)
		useIOSReadiness(t, a, p, hold)
		p.candidate = func(_ context.Context, _ int, state *contracts.NativeCandidate) error {
			unavailableHitPoints(state.Tree)
			state.Tree[0].Text = value
			return nil
		}
		result, release, err := a.ReadNative(context.Background(), "w", hold.HoldID, "", contracts.NativeReadRequest{Property: "text", Selector: map[string]any{"id": "login"}})
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if !result.Available || result.Value != value || p.candidates.Load() != 1 || p.full.Load() != 0 || len(p.inputs()) != 0 {
			t.Fatal(result, p.candidates.Load(), p.full.Load(), p.inputs())
		}
		if err := contracts.Validate("NativeReadResult", result); err != nil {
			t.Fatal(err)
		}
		body, _, releaseBody, err := a.Evidence.ReadOwned(context.Background(), result.EvidenceRefs[0], "w")
		if err != nil {
			t.Fatal(err)
		}
		var evidence struct{ Result contracts.NativeReadResult }
		err = json.Unmarshal(body, &evidence)
		releaseBody()
		if err != nil || evidence.Result.Value != value {
			t.Fatal("read evidence changed the actual value", evidence, err)
		}
		observations, err := a.Store.List(context.Background(), "observation", "w")
		if err != nil || len(observations) != 0 {
			t.Fatal("a value read was published as an input anchor", observations, err)
		}
	}
}

func TestNativeReadPreservesFalseAndDoesNotInventUnavailableFacts(t *testing.T) {
	for _, known := range []bool{false, true} {
		a, p, hold := compoundFixture(t)
		p.candidate = func(_ context.Context, _ int, state *contracts.NativeCandidate) error {
			state.Tree[0].Focused = nil
			if known {
				state.Tree[0].Focused = boolRef(false)
			}
			return nil
		}
		result, release, err := a.ReadNative(context.Background(), "w", hold.HoldID, "", contracts.NativeReadRequest{Property: "focused", Selector: map[string]any{"id": "login"}})
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if result.Available != known || known && result.Value != false || !known && result.Value != nil {
			t.Fatal(result)
		}
		if err := contracts.Validate("NativeReadResult", result); err != nil {
			t.Fatal("false or unavailable was lost in the value contract", result, err)
		}
	}
}

func TestNativeReadQueryRequirementsSelectFullFactsBeforeReading(t *testing.T) {
	a, p, hold := compoundFixture(t)
	useIOSReadiness(t, a, p, hold)
	result, release, err := a.ReadNative(context.Background(), "w", hold.HoldID, "", contracts.NativeReadRequest{Property: "count", Selector: map[string]any{"id": "login", "clickable": true}})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !result.Available || result.Value != int64(1) || p.candidates.Load() != 0 || p.full.Load() != 1 || len(p.inputs()) != 0 {
		t.Fatal(result, p.candidates.Load(), p.full.Load(), p.inputs())
	}
	observations, err := a.Store.List(context.Background(), "observation", "w")
	if err != nil || len(observations) != 0 || len(result.EvidenceRefs) != 1 {
		t.Fatal("complete property facts became input anchors", observations, result, err)
	}
}

func TestNativeReadResamplesChangedCapturesOnlyWithinCallerDeadline(t *testing.T) {
	changed := nativeReadError(t, "NATIVE_OBSERVATION_CAPTURE_CHANGED")
	failed := nativeReadError(t, "NATIVE_OBSERVATION_CAPTURE_FAILED")
	for _, mode := range []string{"changed", "no-deadline", "permanent", "untrusted-message"} {
		t.Run(mode, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			p.candidate = func(_ context.Context, call int, value *contracts.NativeCandidate) error {
				switch mode {
				case "changed":
					if call <= 2 {
						return changed
					}
				case "no-deadline":
					return changed
				case "permanent":
					return failed
				case "untrusted-message":
					return errors.New("NATIVE_OBSERVATION_CAPTURE_CHANGED")
				}
				value.Tree[0].Text = "confirmed native value"
				return nil
			}
			ctx := context.Background()
			if mode == "changed" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
			}
			result, release, err := a.ReadNative(ctx, "w", hold.HoldID, "", contracts.NativeReadRequest{Property: "text", Selector: map[string]any{"id": "login"}})
			if release != nil {
				defer release()
			}
			if mode == "changed" {
				if err != nil || !result.Available || result.Value != "confirmed native value" || len(result.EvidenceRefs) != 1 {
					t.Fatal("changed capture supplied a value or blocked the next valid read", result, err)
				}
			} else {
				want := "OBSERVATION_NATIVE_CAPTURE_FAILED"
				if mode == "no-deadline" {
					want = "OBSERVATION_CAPTURE_CHANGED"
				}
				if ObservationFailureCode(err) != want || release != nil || len(result.EvidenceRefs) != 0 {
					t.Fatal("invalid capture was published or a permanent error changed meaning", result, err)
				}
			}
			reads := int32(1)
			if mode == "changed" {
				reads = 3
			}
			if p.candidates.Load() != reads || p.full.Load() != 0 || len(p.inputs()) != 0 {
				t.Fatal("property read retried input or changed its selected source", p.candidates.Load(), p.full.Load(), p.inputs())
			}
			observations, err := a.Store.List(context.Background(), "observation", "w")
			if err != nil || len(observations) != 0 {
				t.Fatal("discarded property captures became input observations", observations, err)
			}
		})
	}
}

func TestNativeReadCannotAuthorizeNativeInput(t *testing.T) {
	a, p, hold := compoundFixture(t)
	result, release, err := a.ReadNative(context.Background(), "w", hold.HoldID, "", contracts.NativeReadRequest{Property: "count", Selector: map[string]any{"id": "login"}})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var workspace contracts.Workspace
	if _, err := a.Store.Get(context.Background(), "workspace", "w", &workspace); err != nil {
		t.Fatal(err)
	}
	device, err := a.Device(context.Background(), hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Input(context.Background(), "w", hold.HoldID, "", "read-is-not-an-anchor", "tap", map[string]any{"app": workspace.Apps[device.Platform], "selector": map[string]any{"id": "login"}}, result.ReadID)
	if !errors.Is(err, store.ErrNotFound) || len(p.inputs()) != 0 {
		t.Fatal("read value became permission to click", result, err, p.inputs())
	}
}

func TestNativeReadCancellationDoesNotPublishLateValuesOrFenceInput(t *testing.T) {
	a, p, hold := compoundFixture(t)
	entered, releaseSDK := make(chan struct{}), make(chan struct{})
	p.candidate = func(_ context.Context, _ int, _ *contracts.NativeCandidate) error {
		close(entered)
		<-releaseSDK
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, release, err := a.ReadNative(ctx, "w", hold.HoldID, "", contracts.NativeReadRequest{Property: "count", Selector: map[string]any{"id": "login"}})
		if release != nil {
			release()
		}
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("read never entered the native provider: %v", err)
	}
	cancel()
	close(releaseSDK)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	device, err := a.Device(context.Background(), hold.DeviceID)
	if err != nil || device.Fenced || len(p.inputs()) != 0 {
		t.Fatal("a cancelled pure read changed input state", device, p.inputs(), err)
	}
	items, err := a.Store.List(context.Background(), "evidence", "w")
	if err != nil || len(items) != 0 {
		t.Fatal("late read data was published after cancellation", items, err)
	}
}
