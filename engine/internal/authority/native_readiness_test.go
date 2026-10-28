package authority

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// This adapter supplies iOS-shaped scripted facts to the real Authority. It
// does not load XCTest, simulate a device, or establish iOS runtime acceptance.
type iosReadinessFixture struct{ *compoundProvider }

func (*iosReadinessFixture) Platform() string { return "ios" }
func (p *iosReadinessFixture) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	value, err := p.compoundProvider.Observe(ctx, d, projection, options)
	if err != nil {
		return value, err
	}
	var capture contracts.NativeCaptureEvidence
	if err = contracts.DecodeJSON(value.Capture, &capture); err != nil {
		return value, err
	}
	if projection == contracts.ObserveCombined {
		capture.Method = "ios-xctest-bookends-v1"
	}
	value.Capture, err = json.Marshal(capture)
	return value, err
}
func useIOSReadiness(t *testing.T, a *Authority, p *compoundProvider, hold contracts.Hold) {
	t.Helper()
	ctx := context.Background()
	d, err := a.Device(ctx, hold.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	d.Platform = "ios"
	if err = a.Store.Put(ctx, "device", d.DeviceID, "", d); err != nil {
		t.Fatal(err)
	}
	var workspace contracts.Workspace
	if _, err = a.Store.Get(ctx, "workspace", "w", &workspace); err != nil {
		t.Fatal(err)
	}
	workspace.Apps["ios"] = workspace.Apps["android"]
	if err = a.Store.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	a.providers["ios"] = &iosReadinessFixture{p}
}
func unavailableHitPoints(nodes []contracts.UINode) {
	for i := range nodes {
		nodes[i].Clickable = false
		nodes[i].UnavailableFields = append(nodes[i].UnavailableFields, "clickable")
		unavailableHitPoints(nodes[i].Children)
	}
}

func TestNativeCaptureRequirementsFollowTheConsumer(t *testing.T) {
	for _, operation := range []string{"action", "wait", "scroll", "collect"} {
		t.Run(operation, func(t *testing.T) {
			var a *Authority
			var p *compoundProvider
			var hold contracts.Hold
			if operation == "scroll" || operation == "collect" {
				a, p, hold, _ = nativePages(t, []func() []contracts.UINode{func() []contracts.UINode {
					return nativeList([]string{"key"}, true, true, true)
				}})
			} else {
				a, p, hold = compoundFixture(t)
			}
			var plans []providers.CaptureOptions
			var current providers.CaptureOptions
			p.captureOptions = func(options providers.CaptureOptions) {
				current = options
				plans = append(plans, options)
			}
			p.candidateOptions = p.captureOptions
			original := p.candidate
			p.candidate = func(ctx context.Context, call int, value *contracts.NativeCandidate) error {
				if original != nil {
					if err := original(ctx, call, value); err != nil {
						return err
					}
				}
				if !current.Keyboard {
					value.KeyboardVisible = nil
				}
				return nil
			}
			// Model a platform whose keyboard fact requires an auxiliary
			// source. An omitted requirement remains unknown, never false.
			p.fullRead = func(_ context.Context, _ int, observation *providers.RawObservation) error {
				if !current.Keyboard {
					observation.KeyboardVisible = nil
				}
				return nil
			}
			ctx := context.Background()
			switch operation {
			case "action":
				result, err := a.ActionNative(ctx, "w", hold.HoldID, "", tapRequest("required-facts"))
				requireNativeOutcome(t, result, err, "succeeded")
			case "wait":
				result, err := a.WaitNative(ctx, "w", hold.HoldID, "", contracts.NativeWaitRequest{Selector: map[string]any{"id": "login"}, TimeoutMs: 2000})
				if err != nil || result.Status != "matched" {
					t.Fatal(result, err)
				}
			case "scroll":
				result, err := a.ScrollNative(ctx, "w", hold.HoldID, "", contracts.NativeScrollRequest{OperationID: "required-facts", Selector: map[string]any{"id": "target"}, Container: map[string]any{"id": "list"}, TimeoutMs: 2000})
				requireNativeOutcome(t, result, err, "noop")
			case "collect":
				result, err := a.CollectNative(ctx, "w", hold.HoldID, "", collectRequest("required-facts"))
				requireNativeOutcome(t, result, err, "succeeded")
			}
			wanted := 2
			if operation == "wait" {
				wanted = 1
			}
			if len(plans) != wanted {
				t.Fatal("unexpected native capture count", plans)
			}
			for _, plan := range plans {
				if plan.Keyboard != (operation == "scroll" || operation == "collect") {
					t.Fatal("capture omitted a consumed fact or collected unrelated metadata", operation, plan)
				}
			}
		})
	}
}
func TestIOSReadinessUsesOnlyTheFinalRetainedInputFrame(t *testing.T) {
	a, p, h := compoundFixture(t)
	useIOSReadiness(t, a, p, h)
	var candidate, retained providers.CaptureOptions
	p.candidateOptions = func(options providers.CaptureOptions) { candidate = options }
	p.captureOptions = func(options providers.CaptureOptions) { retained = options }
	p.candidate = func(_ context.Context, _ int, value *contracts.NativeCandidate) error {
		unavailableHitPoints(value.Tree)
		return nil
	}
	result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("ios-retained"))
	requireNativeOutcome(t, result, err, "succeeded")
	if p.candidates.Load() != 1 || p.full.Load() != 1 || len(p.inputs()) != 1 {
		t.Fatal(p.candidates.Load(), p.full.Load(), p.inputs())
	}
	if len(candidate.Fields) == 0 || containsString(candidate.Fields, "text") || containsString(candidate.Fields, "focused") || len(retained.Fields) != 0 {
		t.Fatal("probe collected unrelated values or projected the retained input capture", candidate, retained)
	}
	var full contracts.Observation
	if _, err = a.Store.Get(context.Background(), "observation", result.ObservationID, &full); err != nil {
		t.Fatal(err)
	}
	if !full.Tree[0].Clickable || containsString(full.Tree[0].UnavailableFields, "clickable") || p.inputs()[0].Observation.CaptureSeq != full.CaptureSeq {
		t.Fatal("input or evidence used another capture", full, p.inputs())
	}
}

func TestIOSActionWaitsForTheRetainedNativeHitPointBeforeAdmission(t *testing.T) {
	a, p, h := compoundFixture(t)
	useIOSReadiness(t, a, p, h)
	var blockedSequence string
	p.candidate = func(_ context.Context, _ int, value *contracts.NativeCandidate) error {
		unavailableHitPoints(value.Tree)
		return nil
	}
	p.capture = func(call int, value *providers.RawObservation) {
		value.Tree[0].Clickable = call > 1
		if call == 1 {
			blockedSequence = value.CaptureSeq
		}
	}
	p.input = func(command contracts.NativeCommand) error {
		if command.Observation.CaptureSeq == blockedSequence {
			return errors.New("INPUT_ADMITTED_WITH_KNOWN_UNHITTABLE_TARGET")
		}
		return nil
	}
	result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("ios-hit-point-readiness"))
	requireNativeOutcome(t, result, err, "succeeded")
	if len(p.inputs()) != 1 || len(result.InputRefs) != 1 || p.full.Load() != 2 {
		t.Fatal("known unhittable samples must wait without admitting native input", result, p.inputs(), p.full.Load())
	}
}

func TestIOSActionDoesNotTurnUnavailableHitPointsIntoWaiting(t *testing.T) {
	a, p, h := compoundFixture(t)
	useIOSReadiness(t, a, p, h)
	p.candidate = func(_ context.Context, _ int, value *contracts.NativeCandidate) error {
		unavailableHitPoints(value.Tree)
		return nil
	}
	p.capture = func(_ int, value *providers.RawObservation) { unavailableHitPoints(value.Tree) }
	result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("ios-hit-point-unavailable"))
	requireNativeOutcome(t, result, err, "failed")
	if result.Code != "CLICKABLE_STATE_UNAVAILABLE" || len(p.inputs()) != 0 || p.full.Load() != 1 {
		t.Fatal("unavailable native facts must fail before admission, without polling", result, err, p.inputs(), p.full.Load())
	}
}

func TestAndroidActionDoesNotRequireAClickListenerOnTheTarget(t *testing.T) {
	a, p, h := compoundFixture(t)
	p.candidate = func(_ context.Context, _ int, value *contracts.NativeCandidate) error {
		value.Tree[0].Clickable = false
		return nil
	}
	p.capture = func(_ int, value *providers.RawObservation) { value.Tree[0].Clickable = false }
	result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", tapRequest("android-without-click-listener"))
	requireNativeOutcome(t, result, err, "succeeded")
	if len(p.inputs()) != 1 {
		t.Fatal("Android clickability is a listener property, not native hit-point availability", result, p.inputs())
	}
}

func TestIOSSatisfiedCheckedStateDoesNotRequireAHitPoint(t *testing.T) {
	a, p, h := compoundFixture(t)
	useIOSReadiness(t, a, p, h)
	p.candidate = func(_ context.Context, _ int, value *contracts.NativeCandidate) error {
		unavailableHitPoints(value.Tree)
		value.Tree[0].Checked = boolRef(true)
		return nil
	}
	p.capture = func(_ int, value *providers.RawObservation) {
		value.Tree[0].Clickable = false
		value.Tree[0].Checked = boolRef(true)
	}
	result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", contracts.NativeActionRequest{
		OperationID: "ios-checked-without-hit-point", Action: "setChecked", Selector: map[string]any{"id": "login"},
		Checked: boolRef(true), TimeoutMs: 2000,
	})
	requireNativeOutcome(t, result, err, "noop")
	if len(p.inputs()) != 0 || p.full.Load() != 1 {
		t.Fatal("a satisfied checked state admitted input or waited for an unused hit point", result, p.inputs(), p.full.Load())
	}
}

func TestIOSUnhittableTargetEndsAtTheOriginalActionDeadlineWithoutInput(t *testing.T) {
	a, p, h := compoundFixture(t)
	useIOSReadiness(t, a, p, h)
	p.candidate = func(_ context.Context, _ int, value *contracts.NativeCandidate) error {
		unavailableHitPoints(value.Tree)
		return nil
	}
	p.capture = func(_ int, value *providers.RawObservation) { value.Tree[0].Clickable = false }
	request := tapRequest("ios-hit-point-deadline")
	request.TimeoutMs = 500
	result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
	requireNativeOutcome(t, result, err, "failed")
	if result.Code != "NATIVE_OPERATION_TIMEOUT" || len(p.inputs()) != 0 || len(result.InputRefs) != 0 {
		t.Fatal("unhittable target bypassed its original action deadline or admitted input", result, p.inputs())
	}
}

func TestReadinessProbePreservesSnapshotAndKeyboardRequirements(t *testing.T) {
	a, _, hold := compoundFixture(t)
	scope, err := a.nativeScope(context.Background(), "w", hold.HoldID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []any{map[string]any{"id": "login", "text": "Login"}, map[string]any{"nodeId": "captured:4"}, map[string]any{
		"kind": "descendant", "ancestor": map[string]any{"id": "pane"}, "locator": map[string]any{"text": "row"},
	}} {
		policy, err := scope.readiness([]any{query}, "checked")
		if err != nil {
			t.Fatal(err)
		}
		policy.capture.Keyboard = true
		options := policy.candidateCapture()
		if !options.Keyboard || !containsString(options.CandidateFields(), "text") || !containsString(options.CandidateFields(), "checked") || !containsString(options.CandidateFields(), "keyboardVisible") {
			t.Fatal("probe lost selector, postcondition, or keyboard dependencies", query, options)
		}
		if policy.snapshot && len(options.Fields) != 0 || len(policy.capture.Fields) != 0 || containsString(policy.fields, "keyboardVisible") {
			t.Fatal("snapshot was projected or a probe mutated its capture plan", query, policy, options)
		}
	}
}
func TestIOSClickableSelectorsChooseCompleteReadsBeforeDispatch(t *testing.T) {
	for _, clicked := range []bool{false, true} {
		t.Run(map[bool]string{false: "known_false", true: "known_true"}[clicked], func(t *testing.T) {
			a, p, h := compoundFixture(t)
			useIOSReadiness(t, a, p, h)
			p.candidate = func(_ context.Context, _ int, _ *contracts.NativeCandidate) error {
				t.Error("explicit clickability used a cheap read")
				return nil
			}
			p.capture = func(_ int, value *providers.RawObservation) { value.Tree[0].Clickable = clicked }
			result, err := a.WaitNative(context.Background(), "w", h.HoldID, "", contracts.NativeWaitRequest{Selector: map[string]any{"id": "login", "clickable": clicked}, Condition: "visible", TimeoutMs: 2000})
			if err != nil || result.Status != "matched" || result.Observation == nil || p.candidates.Load() != 0 || p.full.Load() != 1 {
				t.Fatal(result, err, p.candidates.Load(), p.full.Load())
			}
		})
	}
	a, p, h := compoundFixture(t)
	useIOSReadiness(t, a, p, h)
	request := tapRequest("ios-full")
	request.Selector = map[string]any{"kind": "and", "locators": []any{map[string]any{"id": "login"}, map[string]any{"clickable": true}}}
	result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", request)
	requireNativeOutcome(t, result, err, "succeeded")
	if p.candidates.Load() != 0 || p.full.Load() != 2 || len(p.inputs()) != 1 || len(result.ObservationRefs) != 2 {
		t.Fatal("complete strategy repeated a third final read", result, p.candidates.Load(), p.full.Load())
	}
}
func TestIOSCompleteReadsNeverTreatUnavailableClickabilityAsAbsenceOrRetryAReadFailure(t *testing.T) {
	for _, mode := range []string{"unknown", "source"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := compoundFixture(t)
			useIOSReadiness(t, a, p, h)
			p.capture = func(_ int, value *providers.RawObservation) {
				if mode == "unknown" {
					value.Tree[0].Clickable = false
					value.Tree[0].UnavailableFields = []string{"clickable"}
				} else {
					value.SessionID = "changed"
				}
			}
			_, err := a.WaitNative(context.Background(), "w", h.HoldID, "", contracts.NativeWaitRequest{Selector: map[string]any{"id": "login", "clickable": false}, Condition: "visible", TimeoutMs: 2000})
			if err == nil || p.candidates.Load() != 0 || p.full.Load() != 1 || len(p.inputs()) != 0 {
				t.Fatal(err, p.candidates.Load(), p.full.Load(), p.inputs())
			}
		})
	}
}
func TestIOSReadinessCoversCheckedPostconditionScrollAndCollection(t *testing.T) {
	t.Run("checked_postcondition", func(t *testing.T) {
		a, p, h := compoundFixture(t)
		useIOSReadiness(t, a, p, h)
		var checked atomic.Bool
		p.candidate = func(_ context.Context, _ int, value *contracts.NativeCandidate) error {
			unavailableHitPoints(value.Tree)
			value.Tree[0].Checked = boolRef(checked.Load())
			return nil
		}
		p.capture = func(_ int, value *providers.RawObservation) { value.Tree[0].Checked = boolRef(checked.Load()) }
		p.input = func(command contracts.NativeCommand) error { checked.Store(true); return nil }
		result, err := a.ActionNative(context.Background(), "w", h.HoldID, "", contracts.NativeActionRequest{OperationID: "checked", Action: "setChecked", Selector: map[string]any{"id": "login"}, Checked: boolRef(true), TimeoutMs: 2000})
		requireNativeOutcome(t, result, err, "succeeded")
		if p.candidates.Load() != 1 || p.full.Load() != 2 || len(p.inputs()) != 1 {
			t.Fatal(result, p.candidates.Load(), p.full.Load())
		}
	})
	t.Run("scroll", func(t *testing.T) {
		a, p, h, _ := nativePages(t, []func() []contracts.UINode{func() []contracts.UINode { return nativeList(nil, false, false, true) }})
		useIOSReadiness(t, a, p, h)
		original := p.candidate
		p.candidate = func(ctx context.Context, call int, value *contracts.NativeCandidate) error {
			if err := original(ctx, call, value); err != nil {
				return err
			}
			unavailableHitPoints(value.Tree)
			return nil
		}
		result, err := a.ScrollNative(context.Background(), "w", h.HoldID, "", contracts.NativeScrollRequest{OperationID: "scroll", Selector: map[string]any{"id": "target"}, Container: map[string]any{"id": "list"}, TimeoutMs: 2000})
		requireNativeOutcome(t, result, err, "noop")
		if p.candidates.Load() != 1 || p.full.Load() != 1 || len(p.inputs()) != 0 {
			t.Fatal(result, p.candidates.Load(), p.full.Load())
		}
	})
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "collect_text", true: "collect_field_clickable"}[explicit], func(t *testing.T) {
			tree := func() []contracts.UINode {
				nodes := nativeList([]string{"key"}, true, true, false)
				row := &nodes[0].Children[1]
				child := *row
				child.NodeID = "value"
				child.ID = "value"
				child.Clickable = true
				child.Children = nil
				row.Children = []contracts.UINode{child}
				return nodes
			}
			a, p, h, _ := nativePages(t, []func() []contracts.UINode{tree})
			useIOSReadiness(t, a, p, h)
			original := p.candidate
			p.candidate = func(ctx context.Context, call int, value *contracts.NativeCandidate) error {
				if err := original(ctx, call, value); err != nil {
					return err
				}
				unavailableHitPoints(value.Tree)
				return nil
			}
			request := collectRequest("collect")
			if explicit {
				request.Fields["key"] = contracts.NativeCollectField{Attribute: "text", Selector: map[string]any{"id": "value", "clickable": true}}
			}
			result, err := a.CollectNative(context.Background(), "w", h.HoldID, "", request)
			requireNativeOutcome(t, result, err, "succeeded")
			wantCandidates, wantFull := int32(1), int32(1)
			if explicit {
				wantCandidates, wantFull = 0, 2
			}
			if p.candidates.Load() != wantCandidates || p.full.Load() != wantFull || len(p.inputs()) != 0 {
				t.Fatal(result, p.candidates.Load(), p.full.Load())
			}
		})
	}
}
func TestReadinessSignatureDoesNotMutateRawFactsOrIgnoreOtherUnavailableAttributes(t *testing.T) {
	node := contracts.UINode{NodeID: "capture", Clickable: true, UnavailableFields: []string{"text", "clickable"}, Children: []contracts.UINode{{NodeID: "child"}}}
	policy := nativeReadiness{omitClickable: true, fields: []string{"text", "clickable"}}
	projection := policy.signatureNode(node)
	if !node.Clickable || !reflect.DeepEqual(node.UnavailableFields, []string{"text", "clickable"}) || len(node.Children) != 1 {
		t.Fatal("signature changed raw facts", node)
	}
	encoded, err := json.Marshal(projection)
	if err != nil || string(encoded) != `{"text":{"Available":false,"Value":null}}` {
		t.Fatal(projection)
	}
}

func TestIOSCompleteStrategyKeepsCancellationAndSameSequenceConflictGuards(t *testing.T) {
	for _, mode := range []string{"cancel", "same_sequence_conflict"} {
		t.Run(mode, func(t *testing.T) {
			a, p, h := compoundFixture(t)
			useIOSReadiness(t, a, p, h)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p.capture = func(call int, value *providers.RawObservation) {
				if mode == "cancel" {
					cancel()
					return
				}
				value.CaptureSeq = "100"
				if call == 2 {
					value.Tree[0].Text = "same sequence changed content"
				}
			}
			request := tapRequest("full-guard")
			request.Selector = map[string]any{"id": "login", "clickable": true}
			result, err := a.ActionNative(ctx, "w", h.HoldID, "", request)
			requireNativeOutcome(t, result, err, "failed")
			code, reads := "NATIVE_OPERATION_CANCELLED", int32(1)
			if mode != "cancel" {
				code, reads = "ACTIONABILITY_CAPTURE_CONFLICT", 2
			}
			if result.Code != code || p.full.Load() != reads || p.candidates.Load() != 0 || len(p.inputs()) != 0 {
				t.Fatal(result, p.full.Load(), p.candidates.Load(), p.inputs())
			}
		})
	}
}
