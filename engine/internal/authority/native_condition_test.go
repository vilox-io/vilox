package authority

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func TestNativeConditionNegativeVisibilityRequiresCompleteKnownFacts(t *testing.T) {
	visible := contracts.UINode{NodeID: "target", ID: "target", Bounds: []int64{0, 0, 40, 40}, Visible: boolRef(true)}
	hidden := visible
	hidden.Visible = boolRef(false)
	unknown := visible
	unknown.Visible = nil
	unavailable := visible
	unavailable.UnavailableFields = []string{"visible"}
	ambiguous := visible
	ambiguous.NodeID = "another"
	for _, tc := range []struct {
		name     string
		nodes    []contracts.UINode
		complete bool
		expected any
		matched  bool
		err      string
	}{
		{"visible defaults positive", []contracts.UINode{visible}, true, nil, true, ""},
		{"visible is not hidden", []contracts.UINode{visible}, true, false, false, ""},
		{"hidden matches negative", []contracts.UINode{hidden}, true, false, true, ""},
		{"hidden does not match positive", []contracts.UINode{hidden}, true, true, false, ""},
		{"absence matches negative", nil, true, false, true, ""},
		{"absence does not match positive", nil, true, true, false, ""},
		{"incomplete absence is unknown", nil, false, false, false, "SELECTOR_FACTS_UNAVAILABLE"},
		{"unknown visibility is not hidden", []contracts.UINode{unknown}, true, false, false, "VISIBLE_STATE_UNAVAILABLE"},
		{"unavailable visibility is not hidden", []contracts.UINode{unavailable}, true, false, false, "VISIBLE_STATE_UNAVAILABLE"},
		{"ambiguous target is not hidden", []contracts.UINode{visible, ambiguous}, true, false, false, "LOCATOR_AMBIGUOUS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observation := contracts.Observation{Tree: tc.nodes, TreeStructure: "flat", TreeComplete: boolRef(tc.complete)}
			matched, err := NativeCondition(observation, contracts.NativeWaitRequest{Selector: map[string]any{"id": "target"}, Condition: "visible", Expected: tc.expected})
			code := ""
			if err != nil {
				code = err.Error()
			}
			if matched != tc.matched || code != tc.err {
				t.Fatalf("matched=%v err=%v, want matched=%v err=%s", matched, err, tc.matched, tc.err)
			}
		})
	}
}

type conditionDiagnosticProof struct {
	DiagnosticOnly bool  `json:"diagnosticOnly"`
	SourceCurrent  *bool `json:"sourceCurrent"`
	DeviceID       string
	HoldID         string
	ObservedAt     string
	Source         struct {
		CaptureSeq, SessionID, AppContext, CaptureStartedAt, CapturedAt string
		Tree                                                            []contracts.UINode
	}
	ReadError struct {
		Code, Stage, StartedAt, FinishedAt string
		Causes                             []string
	}
	SourceInvalidated struct{ Code, At string }
}

func TestNativeConditionRetainsOnlyLastCompletedSourceOnReadFailure(t *testing.T) {
	for _, mode := range []string{"deadline", "cancelled", "read-failed", "capture-changed"} {
		t.Run(mode, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			useIOSReadiness(t, a, p, hold)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			private := errors.New("original controlled native read error")
			changed := providers.ObservationCaptureChanged(errors.New("bookends no longer describe the same tree"))
			var last contracts.NativeCandidate
			p.candidate = func(ctx context.Context, call int, value *contracts.NativeCandidate) error {
				if call <= 2 {
					value.Tree[0].Text = strings.Repeat("界", 2000) + string(rune('0'+call))
					last = *value
					return nil
				}
				switch mode {
				case "cancelled":
					cancel()
					return ctx.Err()
				case "read-failed":
					return private
				case "capture-changed":
					if call == 3+contracts.ObservationCaptureAttempts {
						<-ctx.Done()
					}
					return changed
				default:
					<-ctx.Done()
					return ctx.Err()
				}
			}
			request := contracts.NativeWaitRequest{Selector: map[string]any{"id": "login"}, Condition: "text", Expected: "not captured", TimeoutMs: 1000}
			result, release, err := a.CheckNativeCondition(ctx, "w", hold.HoldID, "", request)
			if release != nil {
				defer release()
			}
			wantErr := error(context.DeadlineExceeded)
			if mode == "cancelled" {
				wantErr = context.Canceled
			} else if mode == "read-failed" {
				wantErr = private
			}
			if !errors.Is(err, wantErr) || result.Matched || result.ConditionErr != nil || result.State.CaptureSeq != "" || result.State.ObsID != "" || len(result.EvidenceRefs) != 1 {
				t.Fatal("interrupted read lost its history/error or exposed historical state as current", result, err)
			}
			body, item, done, readErr := a.Evidence.ReadOwned(t.Context(), result.EvidenceRefs[0], "w")
			if readErr != nil {
				t.Fatal(readErr)
			}
			defer done()
			var proof conditionDiagnosticProof
			if err := json.Unmarshal(body, &proof); err != nil {
				t.Fatal(err)
			}
			captured, captureErr := time.Parse(time.RFC3339Nano, proof.Source.CapturedAt)
			failed, failureErr := time.Parse(time.RFC3339Nano, proof.ReadError.FinishedAt)
			wantTree, _ := json.Marshal(last.Tree)
			gotTree, _ := json.Marshal(proof.Source.Tree)
			if item.Kind != "native-condition" || !proof.DiagnosticOnly || proof.SourceCurrent == nil || *proof.SourceCurrent || proof.HoldID != hold.HoldID || proof.DeviceID != hold.DeviceID || proof.Source.SessionID != last.SessionID || proof.Source.CaptureSeq != last.CaptureSeq || string(gotTree) != string(wantTree) || proof.ObservedAt != proof.Source.CapturedAt || captureErr != nil || failureErr != nil || !captured.Before(failed) || !slices.Contains(proof.ReadError.Causes, wantErr.Error()) {
				t.Fatal("diagnostic changed source bytes, timing, identity or original error", proof.Source.CaptureSeq, last.CaptureSeq, string(gotTree) == string(wantTree), proof.ReadError, captureErr, failureErr)
			}
			if mode == "capture-changed" && (proof.SourceInvalidated.Code != "OBSERVATION_CAPTURE_CHANGED" || proof.SourceInvalidated.At == "") {
				t.Fatal("discarded capture did not invalidate the historical source", proof)
			}
			wantCalls := int32(3)
			if mode == "capture-changed" {
				wantCalls += contracts.ObservationCaptureAttempts
				invalidated, err := time.Parse(time.RFC3339Nano, proof.SourceInvalidated.At)
				if err != nil || !captured.Before(invalidated) || invalidated.After(failed) {
					t.Fatal("capture invalidation lost the actual sample/failure ordering", proof.SourceInvalidated, err)
				}
			}
			if p.candidates.Load() != wantCalls || p.full.Load() != 0 || len(p.inputs()) != 0 {
				t.Fatal("diagnostic recollected through a fallback or dispatched an input", p.candidates.Load(), p.full.Load(), p.inputs())
			}
			observations, err := a.Store.List(t.Context(), "observation", "w")
			if err != nil || len(observations) != 0 {
				t.Fatal("historical condition source granted input permission", len(observations), err)
			}
		})
	}
}

func TestNativeConditionDiagnosticEvidenceFailureRetainsOriginalReadError(t *testing.T) {
	a, p, hold := compoundFixture(t)
	private := errors.New("original error must survive evidence publication failure")
	p.candidate = func(_ context.Context, call int, state *contracts.NativeCandidate) error {
		if call == 1 {
			state.Tree[0].Text = "last completed source"
			return nil
		}
		var workspace contracts.Workspace
		if _, err := a.Store.Get(t.Context(), "workspace", "w", &workspace); err != nil {
			t.Fatal(err)
		}
		workspace.Evidence["maxBytes"] = "1"
		if err := a.Store.Put(t.Context(), "workspace", "w", "w", workspace); err != nil {
			t.Fatal(err)
		}
		return private
	}
	result, release, err := a.CheckNativeCondition(t.Context(), "w", hold.HoldID, "", contracts.NativeWaitRequest{Selector: map[string]any{"id": "login"}, Condition: "text", Expected: "not captured", TimeoutMs: 1000})
	if release != nil {
		release()
	}
	if !errors.Is(err, private) || !strings.Contains(err.Error(), "INVALID_EVIDENCE_QUOTA") || len(result.EvidenceRefs) != 0 || result.State.CaptureSeq != "" || p.candidates.Load() != 2 || len(p.inputs()) != 0 {
		t.Fatal("evidence failure replaced native error, invented a source or retried capture", result, err)
	}
}

func TestNativeConditionFieldsIncludeVisibilityPredicateAndAllSelectorBranches(t *testing.T) {
	for _, condition := range []string{"", "visible", "text", "checked"} {
		t.Run(condition, func(t *testing.T) {
			a, p, hold := compoundFixture(t)
			useIOSReadiness(t, a, p, hold)
			var options providers.CaptureOptions
			p.candidateOptions = func(value providers.CaptureOptions) { options = value }
			p.candidate = func(_ context.Context, _ int, state *contracts.NativeCandidate) error {
				state.Tree[0].Text = "Ready"
				state.Tree[0].Checked = boolRef(false)
				return nil
			}
			expected := any(nil)
			want := []string{"bounds", "class", "enabled", "id", "visible"}
			if condition == "text" {
				expected = "Ready"
				want = []string{"bounds", "class", "enabled", "id", "text", "visible"}
			} else if condition == "checked" {
				expected = false
				want = []string{"bounds", "checked", "class", "enabled", "id", "visible"}
			}
			result, release, err := a.CheckNativeCondition(context.Background(), "w", hold.HoldID, "", contracts.NativeWaitRequest{
				Selector: map[string]any{"id": "login"}, Condition: condition, Expected: expected,
			})
			if release != nil {
				defer release()
			}
			if err != nil || result.ConditionErr != nil || !result.Matched || !reflect.DeepEqual(options.Fields, want) || options.Keyboard {
				t.Fatal("predicate field plan changed its meaning or read unrelated fields", result, options, want, err)
			}
		})
	}
	// A text assertion can also depend on a negative descendant's focus and
	// check state. Projection cannot discard those selector dependencies.
	a, p, hold := compoundFixture(t)
	useIOSReadiness(t, a, p, hold)
	var fields []string
	p.candidateOptions = func(options providers.CaptureOptions) { fields = options.Fields }
	result, release, err := a.CheckNativeCondition(context.Background(), "w", hold.HoldID, "", contracts.NativeWaitRequest{
		Selector: map[string]any{"kind": "filter", "locator": map[string]any{"id": "login"},
			"hasNot": map[string]any{"focused": true, "checked": true}}, Condition: "text", Expected: "",
	})
	if release != nil {
		defer release()
	}
	if err != nil || result.ConditionErr != nil || !reflect.DeepEqual(fields, []string{"bounds", "checked", "class", "enabled", "focused", "id", "text", "visible"}) {
		t.Fatal(result, fields, err)
	}
}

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
