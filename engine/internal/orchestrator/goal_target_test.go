package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

type modelRefreshProvider struct {
	providers.Provider
	moved bool
}

func (p *modelRefreshProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	o, err := p.Provider.Observe(ctx, d, projection, options)
	if err != nil {
		return o, err
	}
	var capture contracts.NativeCaptureEvidence
	if err := contracts.DecodeJSON(o.Capture, &capture); err != nil {
		return o, err
	}
	o.Tree, err = modelRefreshTree(o.Tree, o.CaptureSeq, p.moved)
	if err != nil {
		return o, err
	}
	// Project each independently read sample, retaining its own native IDs and
	// actionability facts rather than replacing the peer with the primary tree.
	capture.PeerTree, err = modelRefreshTree(capture.PeerTree, o.CaptureSeq, p.moved)
	if err != nil {
		return o, err
	}
	o.Capture, err = json.Marshal(capture)
	return o, err
}

func modelRefreshTree(sample []contracts.UINode, sequence string, moved bool) ([]contracts.UINode, error) {
	if len(sample) < 3 {
		return nil, errors.New("MODEL_REFRESH_FIXTURE_SAMPLE_INCOMPLETE")
	}
	left := contracts.UINode{NodeID: sequence + ":" + sample[0].NodeID + ":left", ID: "left", Text: "Left", Bounds: []int64{0, 0, 360, 640}, Enabled: sample[0].Enabled, Visible: sample[0].Visible}
	right := contracts.UINode{NodeID: sequence + ":" + sample[1].NodeID + ":right", ID: "right", Text: "Right", Bounds: []int64{0, 0, 360, 640}, Enabled: sample[1].Enabled, Visible: sample[1].Visible}
	target := contracts.UINode{NodeID: sequence + ":" + sample[2].NodeID + ":target", ID: "target", Text: "Open", Bounds: []int64{20, 40, 200, 80}, Enabled: sample[2].Enabled, Clickable: true, Visible: sample[2].Visible}
	if moved {
		right.Children = []contracts.UINode{target}
	} else {
		left.Children = []contracts.UINode{target}
	}
	return []contracts.UINode{left, right}, nil
}

func TestModelRefreshRevalidatesRelationshipsBeforeAnyInput(t *testing.T) {
	for _, kind := range []string{"descendant", "has"} {
		t.Run(kind, func(t *testing.T) {
			o, base, attempt := scopedAttempt(t, "hierarchical")
			p := &modelRefreshProvider{Provider: base.Provider}
			o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{p})
			ctx := context.Background()
			original, err := o.agentObservation(ctx, "w", attempt, contracts.ObserveCombined)
			if err != nil {
				t.Fatal(err)
			}
			selector := map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "left"}, "locator": map[string]any{"id": "target"}}
			if kind == "has" {
				selector = map[string]any{"kind": "filter", "locator": map[string]any{"id": "left"}, "has": map[string]any{"id": "target"}}
			}
			p.moved = true
			_, _, err = o.refreshGoalTarget(ctx, "w", attempt, original, "tap", map[string]any{"app": "dev.vilox.fixture", "selector": selector})
			if err == nil || err.Error() != "MODEL_TARGET_CHANGED" {
				t.Fatal("unchanged leaf bypassed changed structural predicate", err)
			}
			if inputs, err := o.Authority.Inputs(ctx, attempt.RunID); err != nil || len(inputs) != 0 {
				t.Fatal("refresh failure dispatched input", inputs, err)
			}
		})
	}
}

func TestModelRefreshPreservesPortableQueryAndRebindsOnlyDirectCaptureReference(t *testing.T) {
	o, base, attempt := scopedAttempt(t, "hierarchical")
	p := &modelRefreshProvider{Provider: base.Provider}
	o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{p})
	ctx := context.Background()
	original, err := o.agentObservation(ctx, "w", attempt, contracts.ObserveCombined)
	if err != nil {
		t.Fatal(err)
	}
	portable := map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "left"}, "locator": map[string]any{"id": "target"}}
	fresh, params, err := o.refreshGoalTarget(ctx, "w", attempt, original, "tap", map[string]any{"app": "dev.vilox.fixture", "selector": portable})
	if err != nil || fresh.ObsID == original.ObsID || !reflect.DeepEqual(params["selector"], portable) {
		t.Fatal("portable query was lost or capture reused", fresh.ObsID, params, err)
	}
	direct := map[string]any{"nodeId": original.Tree[0].Children[0].NodeID, "text": "Open"}
	fresh, params, err = o.refreshGoalTarget(ctx, "w", attempt, original, "tap", map[string]any{"app": "dev.vilox.fixture", "selector": direct})
	if err != nil || object(params, "selector")["nodeId"] != fresh.Tree[0].Children[0].NodeID || direct["nodeId"] != original.Tree[0].Children[0].NodeID {
		t.Fatal("direct capture reference was not safely rebound", params, err)
	}
	compound := map[string]any{"kind": "descendant", "ancestor": map[string]any{"nodeId": original.Tree[0].NodeID}, "locator": map[string]any{"id": "target"}}
	if _, _, err = o.refreshGoalTarget(ctx, "w", attempt, original, "tap", map[string]any{"app": "dev.vilox.fixture", "selector": compound}); err == nil || err.Error() != "MODEL_SELECTOR_CAPTURE_REFERENCE_UNSUPPORTED" {
		t.Fatal("capture references in a relationship were guessed across captures", err)
	}
}

func TestModelCoordinateRefreshRejectsChangedCanvasWithUnchangedNativeTree(t *testing.T) {
	o, provider, attempt, calls := visualFixture(t, func(_ int, _ string) map[string]any {
		t.Error("refresh must not infer again")
		return nil
	})
	original, err := o.agentObservation(context.Background(), "w", attempt, contracts.ObserveCombined)
	if err != nil {
		t.Fatal(err)
	}
	provider.changed.Store(true)
	for _, operation := range []string{"tap", "swipe"} {
		_, _, err := o.refreshGoalTarget(context.Background(), "w", attempt, original, operation, map[string]any{"x": 180, "y": 320})
		if err == nil || err.Error() != "MODEL_IMAGE_CHANGED" || provider.inputs.Load() != 0 || calls.Load() != 0 {
			t.Fatal("old image coordinates admitted against changed canvas", operation, err)
		}
	}
}
