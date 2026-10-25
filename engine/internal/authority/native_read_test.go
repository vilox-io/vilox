package authority

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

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

func TestNativeReadDiscardsOnlyProvenChangedCapturesWithinTheSharedLimit(t *testing.T) {
	changed := nativeReadError(t, "NATIVE_OBSERVATION_CAPTURE_CHANGED")
	failed := nativeReadError(t, "NATIVE_OBSERVATION_CAPTURE_FAILED")
	for _, mode := range []string{"changed", "exhausted", "permanent", "untrusted-message"} {
		t.Run(mode, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			p.candidate = func(_ context.Context, call int, value *contracts.NativeCandidate) error {
				switch mode {
				case "changed":
					if call < contracts.ObservationCaptureAttempts {
						return changed
					}
				case "exhausted":
					return changed
				case "permanent":
					return failed
				case "untrusted-message":
					return errors.New("NATIVE_OBSERVATION_CAPTURE_CHANGED")
				}
				value.Tree[0].Text = "confirmed native value"
				return nil
			}
			result, release, err := a.ReadNative(context.Background(), "w", hold.HoldID, "", contracts.NativeReadRequest{Property: "text", Selector: map[string]any{"id": "login"}})
			if release != nil {
				defer release()
			}
			if mode == "changed" {
				if err != nil || !result.Available || result.Value != "confirmed native value" || len(result.EvidenceRefs) != 1 {
					t.Fatal("changed capture supplied a value or blocked the next valid read", result, err)
				}
			} else {
				want := "OBSERVATION_NATIVE_CAPTURE_FAILED"
				if mode == "exhausted" {
					want = "OBSERVATION_CAPTURE_CHANGED"
				}
				if ObservationFailureCode(err) != want || release != nil || len(result.EvidenceRefs) != 0 {
					t.Fatal("invalid capture was published or a permanent error changed meaning", result, err)
				}
			}
			reads := int32(1)
			if mode == "changed" || mode == "exhausted" {
				reads = contracts.ObservationCaptureAttempts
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
