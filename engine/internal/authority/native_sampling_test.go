package authority

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func samplingOrder(p *compoundProvider) *[]string {
	order := &[]string{}
	p.candidateOptions = func(providers.CaptureOptions) { *order = append(*order, "candidate") }
	p.captureOptions = func(providers.CaptureOptions) { *order = append(*order, "full") }
	return order
}

func TestNativeSamplingUsesOnlyTheFactsAndFinalFrameNeeded(t *testing.T) {
	t.Run("ready_action", func(t *testing.T) {
		a, p, hold := compoundFixture(t)
		order := samplingOrder(p)
		result, err := a.ActionNative(context.Background(), "w", hold.HoldID, "", tapRequest("two-samples"))
		requireNativeOutcome(t, result, err, "succeeded")
		if !reflect.DeepEqual(*order, []string{"candidate", "full"}) || len(result.ObservationRefs) != 1 || len(p.inputs()) != 1 {
			t.Fatal("ready action repeated sampling or admitted a transient frame", *order, result)
		}
	})
	t.Run("ready_condition", func(t *testing.T) {
		a, p, hold := compoundFixture(t)
		order := samplingOrder(p)
		result, err := a.WaitNative(context.Background(), "w", hold.HoldID, "", contracts.NativeWaitRequest{Selector: map[string]any{"id": "login"}, TimeoutMs: 2000})
		if err != nil || result.Status != "matched" || result.Observation == nil || !reflect.DeepEqual(*order, []string{"full"}) || len(p.inputs()) != 0 {
			t.Fatal("ready read waited for redundant samples", result, *order, err)
		}
	})
	t.Run("busy_condition", func(t *testing.T) {
		a, p, hold := compoundFixture(t)
		order := samplingOrder(p)
		p.capture = func(call int, value *providers.RawObservation) {
			value.Tree[0].Text = "new value"
			if call == 1 {
				value.Tree[0].Text = "old value"
			}
		}
		p.candidate = func(_ context.Context, call int, value *contracts.NativeCandidate) error {
			value.Tree[0].Text = "new value"
			if call == 1 {
				value.Tree[0].Text = "old value"
			}
			return nil
		}
		result, err := a.WaitNative(context.Background(), "w", hold.HoldID, "", contracts.NativeWaitRequest{Selector: map[string]any{"id": "login"}, Condition: "text", Expected: "new value", TimeoutMs: 2000})
		if err != nil || result.Status != "matched" || result.Observation == nil || result.Observation.Tree[0].Text != "new value" || !reflect.DeepEqual(*order, []string{"full", "candidate", "candidate", "full"}) || len(p.inputs()) != 0 {
			t.Fatal("unsatisfied condition repeated full captures or returned transient facts", result, *order, err)
		}
	})
}

func TestNativeSamplingNeverChangesSourceOnReadFailure(t *testing.T) {
	for _, stable := range []bool{false, true} {
		t.Run(map[bool]string{false: "condition", true: "action"}[stable], func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			order := samplingOrder(p)
			failure := errors.New("original source unavailable")
			p.candidate = func(context.Context, int, *contracts.NativeCandidate) error { return failure }
			p.fullRead = func(context.Context, int, *providers.RawObservation) error { return failure }
			if stable {
				result, err := a.ActionNative(context.Background(), "w", hold.HoldID, "", tapRequest("failed-source"))
				requireNativeOutcome(t, result, err, "failed")
				if !reflect.DeepEqual(*order, []string{"candidate"}) {
					t.Fatal("failed candidate selected another source", *order)
				}
			} else {
				_, err := a.WaitNative(context.Background(), "w", hold.HoldID, "", contracts.NativeWaitRequest{Selector: map[string]any{"id": "login"}, TimeoutMs: 2000})
				if err == nil || !reflect.DeepEqual(*order, []string{"full"}) {
					t.Fatal("failed complete read selected another source", *order, err)
				}
			}
			if len(p.inputs()) != 0 {
				t.Fatal("read failure admitted input", p.inputs())
			}
		})
	}
}
