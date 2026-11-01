package authority

import (
	"context"
	"errors"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func TestNativeReadWaitReadsTheSameFrameOnceTheTargetExists(t *testing.T) {
	a, p, hold := compoundFixture(t)
	useIOSReadiness(t, a, p, hold)
	p.candidate = func(_ context.Context, call int, state *contracts.NativeCandidate) error {
		if call == 1 {
			state.Tree = nil
		} else {
			state.Tree[0].Text = "9007199254740993🙂"
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, release, err := a.ReadNative(ctx, "w", hold.HoldID, "", contracts.NativeReadRequest{Property: "text", Selector: map[string]any{"id": "login"}, Wait: true})
	if release != nil {
		defer release()
	}
	if err != nil || !result.Available || result.Value != "9007199254740993🙂" || result.Code != "" || p.candidates.Load() != 2 || p.full.Load() != 0 || len(p.inputs()) != 0 {
		t.Fatal(result, p.candidates.Load(), p.full.Load(), err)
	}
	observations, err := a.Store.List(ctx, "observation", "w")
	if err != nil || len(observations) != 0 {
		t.Fatal("wait read invented an input anchor", observations, err)
	}
}

func TestNativeReadWaitMissingTargetUsesOnlyTheOwningBudget(t *testing.T) {
	for _, mode := range []string{"snapshot", "zero", "explicit", "parent", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			useIOSReadiness(t, a, p, hold)
			p.candidate = func(_ context.Context, _ int, state *contracts.NativeCandidate) error { state.Tree = nil; return nil }
			request := contracts.NativeReadRequest{Property: "text", Selector: map[string]any{"id": "login"}, Wait: mode != "snapshot"}
			ctx := context.Background()
			cancel := func() {}
			switch mode {
			case "zero":
				zero := int64(0)
				request.TimeoutMs = &zero
			case "explicit":
				budget := int64(35)
				request.TimeoutMs = &budget
			case "parent":
				ctx, cancel = context.WithTimeout(ctx, 35*time.Millisecond)
			case "cancel":
				ctx, cancel = context.WithCancel(ctx)
				p.candidate = func(_ context.Context, _ int, state *contracts.NativeCandidate) error {
					state.Tree = nil
					cancel()
					return nil
				}
			}
			defer cancel()
			result, release, err := a.ReadNative(ctx, "w", hold.HoldID, "", request)
			if release != nil {
				defer release()
			}
			switch mode {
			case "snapshot":
				if err != nil || result.Available || result.Code != "LOCATOR_NOT_FOUND" || p.candidates.Load() != 1 {
					t.Fatal(result, err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			default:
				if err == nil || err.Error() != "LOCATOR_READ_TIMEOUT" {
					t.Fatal(result, err)
				}
			}
			if mode == "zero" && p.candidates.Load() != 1 {
				t.Fatal("zero budget waited for another capture", p.candidates.Load())
			}
		})
	}
}

func TestNativeReadWaitRejectsUnknownOrAmbiguousFactsWithoutWaiting(t *testing.T) {
	for _, mode := range []string{"unavailable", "ambiguous", "incomplete"} {
		t.Run(mode, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			useIOSReadiness(t, a, p, hold)
			p.candidate = func(_ context.Context, _ int, state *contracts.NativeCandidate) error {
				switch mode {
				case "unavailable":
					state.Tree[0].UnavailableFields = append(state.Tree[0].UnavailableFields, "text")
				case "ambiguous":
					state.Tree = append(state.Tree, state.Tree[0])
					state.Tree[len(state.Tree)-1].NodeID = "another"
				case "incomplete":
					state.TreeComplete = false
				}
				return nil
			}
			_, release, err := a.ReadNative(context.Background(), "w", hold.HoldID, "", contracts.NativeReadRequest{Property: "text", Selector: map[string]any{"id": "login"}, Wait: true})
			if release != nil {
				defer release()
			}
			want := map[string]string{"unavailable": "ATTRIBUTE_UNAVAILABLE", "ambiguous": "LOCATOR_AMBIGUOUS", "incomplete": "SELECTOR_RESOLUTION_UNVERIFIED"}[mode]
			if err == nil || err.Error() != want || p.candidates.Load() != 1 {
				t.Fatal("unknown facts became a wait", want, err, p.candidates.Load())
			}
		})
	}
}
