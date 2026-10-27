package authority

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

func TestNativeConditionUsesReadEvidenceWithoutCreatingInputObservations(t *testing.T) {
	a, p, hold := compoundFixture(t)
	useIOSReadiness(t, a, p, hold)
	p.candidate = func(_ context.Context, _ int, state *contracts.NativeCandidate) error {
		unavailableHitPoints(state.Tree)
		state.Tree[0].Text = ""
		return nil
	}
	result, release, err := a.CheckNativeCondition(context.Background(), "w", hold.HoldID, "", contracts.NativeWaitRequest{Selector: map[string]any{"id": "login"}, Condition: "text", Expected: "", TimeoutMs: 1000})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if p.candidates.Load() != 1 || p.full.Load() != 0 || len(p.inputs()) != 0 || result.State.ObsID != "" || result.State.TreeRef != "" || result.State.ScreenshotRef != "" || len(result.EvidenceRefs) != 1 {
		t.Fatal("condition created an input/image capture", result, p.candidates.Load(), p.full.Load())
	}
	rows, err := a.Store.List(context.Background(), "observation", "w")
	if err != nil || len(rows) != 0 {
		t.Fatal("semantic read published input permission", len(rows), err)
	}
	body, item, releaseBody, err := a.Evidence.ReadOwned(context.Background(), result.EvidenceRefs[0], "w")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseBody()
	var proof struct {
		Source struct {
			CaptureSeq string
			Tree       []contracts.UINode
		}
	}
	if err = json.Unmarshal(body, &proof); err != nil || item.Kind != "native-condition" || proof.Source.CaptureSeq != result.State.CaptureSeq || len(proof.Source.Tree) == 0 || proof.Source.Tree[0].Text != "" {
		t.Fatal("evidence changed the actual read", proof, err)
	}
}

func TestNativeConditionWaitAndOneSampleShareTheSameReader(t *testing.T) {
	for _, wait := range []bool{false, true} {
		t.Run(map[bool]string{false: "one sample", true: "wait"}[wait], func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			useIOSReadiness(t, a, p, hold)
			p.candidate = func(_ context.Context, call int, state *contracts.NativeCandidate) error {
				state.Tree[0].Text = "Loading"
				if call > 1 {
					state.Tree[0].Text = "Ready"
				}
				return nil
			}
			request := contracts.NativeWaitRequest{Selector: map[string]any{"id": "login"}, Condition: "text", Expected: "Ready"}
			if wait {
				request.TimeoutMs = 1000
			}
			result, release, err := a.CheckNativeCondition(context.Background(), "w", hold.HoldID, "", request)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			matched, err := NativeCondition(result.State, request)
			want := int32(1)
			if wait {
				want = 2
			}
			if err != nil || matched != wait || p.candidates.Load() != want || p.full.Load() != 0 || len(p.inputs()) != 0 {
				t.Fatal(result, matched, p.candidates.Load(), p.full.Load(), err)
			}
		})
	}
}

func TestNativeConditionReadFailureNeverFallsBackOrOutlivesCaller(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "read failed", true: "caller cancelled"}[cancelled], func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			useIOSReadiness(t, a, p, hold)
			ctx := context.Background()
			if cancelled {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
			}
			p.candidate = func(ctx context.Context, _ int, _ *contracts.NativeCandidate) error {
				if cancelled {
					<-ctx.Done()
					return ctx.Err()
				}
				return errors.New("controlled native failure")
			}
			result, release, err := a.CheckNativeCondition(ctx, "w", hold.HoldID, "", contracts.NativeWaitRequest{Selector: map[string]any{"id": "login"}, Condition: "visible", TimeoutMs: 1000})
			if release != nil {
				release()
			}
			if err == nil || len(result.EvidenceRefs) != 0 || p.candidates.Load() != 1 || p.full.Load() != 0 || len(p.inputs()) != 0 {
				t.Fatal("failure was retried, replaced or published", result, err, p.candidates.Load(), p.full.Load())
			}
			if cancelled && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("caller deadline lost", err)
			}
		})
	}
}
