package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"errors"
	"testing"
)

func TestScopeUsesOnlyCapturedDescendants(t *testing.T) {
	visible := true
	node := func(id string, bounds []int64, children ...contracts.UINode) contracts.UINode {
		return contracts.UINode{NodeID: id, ID: id, Bounds: bounds, Visible: &visible, Children: children}
	}
	box := []int64{0, 0, 100, 100}
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &visible, Tree: []contracts.UINode{
		node("root", box,
			node("empty", box),
			node("outside", box),
			node("pane", box, node("child", []int64{50, 50, 150, 150}))),
	}, Projection: "combined"}
	for _, test := range []struct {
		scope, target string
		want          int
	}{
		{"empty", "outside", 0},
		{"empty", "pane", 0},
		{"pane", "child", 1},
		{"root", "child", 1},
	} {
		resolved, err := uiselect.Resolve(observation, map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": test.scope}, "locator": map[string]any{"id": test.target}})
		if err != nil || !resolved.Complete || len(resolved.Nodes) != test.want {
			t.Fatalf("%s/%s: %v, %v", test.scope, test.target, resolved, err)
		}
	}
	// Identity is separate from readiness: a hidden ancestor does not turn a
	// real child into a sibling or erase it from a count/read query.
	hidden := false
	observation.Tree[0].Visible = &hidden
	if resolved, err := uiselect.Resolve(observation, map[string]any{"kind": "descendant", "ancestor": map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "root"}, "locator": map[string]any{"id": "pane"}}, "locator": map[string]any{"id": "child"}}); err != nil || !resolved.Complete || len(resolved.Nodes) != 1 {
		t.Fatal("scope inferred visibility instead of actual ancestry", resolved, err)
	}
	observation.TreeStructure = "flat"
	observation.Tree = []contracts.UINode{node("empty", box), node("outside", box)}
	if _, err := uiselect.Resolve(observation, map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "empty"}, "locator": map[string]any{"id": "outside"}}); !errors.Is(err, uiselect.ErrHierarchyUnavailable) {
		t.Fatal("flat geometry acquired an invented relationship", err)
	}
	if resolved, err := uiselect.Resolve(observation, map[string]any{"id": "outside"}); err != nil || !resolved.Complete || len(resolved.Nodes) != 1 {
		t.Fatal("flat global lookup stopped working", resolved, err)
	}
	observation.TreeStructure = ""
	if _, err := uiselect.Resolve(observation, map[string]any{"id": "outside"}); err == nil || err.Error() != "NATIVE_TREE_STRUCTURE_INVALID" {
		t.Fatal("missing structure acquired a default", err)
	}
}

type changingStructureProvider struct {
	providers.Provider
	structures []string
	reads      int
}

func (p *changingStructureProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, d, projection, options)
	if err != nil {
		return observation, err
	}
	observation.TreeStructure = p.structures[p.reads%len(p.structures)]
	p.reads++
	return observation, nil
}

func TestObservationStoresEachIndependentCaptureStructure(t *testing.T) {
	for _, structure := range []string{"hierarchical", "flat"} {
		t.Run(structure, func(t *testing.T) {
			a, provider, hold := setup(t)
			a.providers[provider.Platform()] = &changingStructureProvider{Provider: provider, structures: []string{structure}}
			observation, err := a.Observe(context.Background(), "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
			if err != nil || observation.TreeStructure != structure {
				t.Fatal("producer structure was discarded", observation.TreeStructure, err)
			}
			var stored contracts.Observation
			if _, err = a.Store.GetScoped(context.Background(), "observation", observation.ObsID, "w", &stored); err != nil || stored.TreeStructure != structure || stored.TreeRef != observation.TreeRef || stored.CaptureSeq != observation.CaptureSeq {
				t.Fatal("stored observation lost native structure/tree binding", stored, err)
			}
			if err := a.CurrentObservation(context.Background(), "w", hold.HoldID, stored); err != nil {
				t.Fatal("stored current observation rejected", err)
			}
			stored.TreeStructure = ""
			if err := a.CurrentObservation(context.Background(), "w", hold.HoldID, stored); err == nil {
				t.Fatal("current observation accepted omitted structure")
			}
		})
	}
	a, provider, hold := setup(t)
	changing := &changingStructureProvider{Provider: provider, structures: []string{"hierarchical", "flat"}}
	a.providers[provider.Platform()] = changing
	for _, want := range changing.structures {
		observation, err := a.Observe(context.Background(), "w", hold.HoldID, contracts.ObserveCombined, providers.CaptureOptions{Keyboard: true})
		if err != nil || observation.TreeStructure != want {
			t.Fatal("independent native sample lost its structure", observation, err)
		}
	}
	if changing.reads != 2 {
		t.Fatal("Engine repeated complete captures", changing.reads)
	}
	// Cross-capture identity changes are rejected by the author API's independent
	// two-sample readiness contract, not by a second hidden Engine capture.
}
