package authority

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func selectorBool(value bool) *bool       { return &value }
func selectorString(value string) *string { return &value }
func selectorFixture() contracts.Observation {
	child := func(nodeID, id, text string) contracts.UINode {
		return contracts.UINode{NodeID: nodeID, ID: id, Text: text, Enabled: true, Visible: selectorBool(true), Bounds: []int64{0, 0, 20, 20}}
	}
	first, second := child("capture:1", "row", "第一行 猫"), child("capture:3", "row", "Second É猫")
	first.Children = []contracts.UINode{child("capture:2", "badge", "已选")}
	second.Children = []contracts.UINode{child("capture:4", "badge", "可用")}
	first.Label = selectorString("")
	first.Selected = selectorBool(false)
	return contracts.Observation{ObsID: "observation", TreeStructure: "hierarchical", TreeComplete: selectorBool(true), Tree: []contracts.UINode{
		{NodeID: "capture:0", ID: "list", Text: "", Enabled: true, Scrollable: selectorBool(true), Children: []contracts.UINode{first, second}},
		child("capture:5", "outside", "已选"),
	}}
}
func selectorIDs(nodes []contracts.UINode) []string {
	result := []string{}
	for _, node := range nodes {
		result = append(result, node.NodeID)
	}
	return result
}

func TestSelectorCompositionUsesOneCapturedTreeAndOrder(t *testing.T) {
	observation := selectorFixture()
	tests := []struct {
		name     string
		selector map[string]any
		ids      []string
	}{
		{"exact", map[string]any{"id": "row", "text": "第一行 猫"}, []string{"capture:1"}},
		{"empty text is known", map[string]any{"id": "list", "text": ""}, []string{"capture:0"}},
		{"contains Unicode", map[string]any{"text": map[string]any{"mode": "contains", "value": "猫"}}, []string{"capture:1", "capture:3"}},
		{"RE2 Unicode case", map[string]any{"text": map[string]any{"mode": "regex", "pattern": "^second é猫$", "flags": "i"}}, []string{"capture:3"}},
		{"intersection", map[string]any{"kind": "and", "locators": []any{map[string]any{"id": "row"}, map[string]any{"text": map[string]any{"mode": "contains", "value": "第一"}}}}, []string{"capture:1"}},
		{"union is tree ordered and deduplicated", map[string]any{"kind": "or", "locators": []any{map[string]any{"nodeId": "capture:3"}, map[string]any{"id": "row"}}}, []string{"capture:1", "capture:3"}},
		{"descendant excludes matching outside sibling", map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "row"}, "locator": map[string]any{"text": "已选"}}, []string{"capture:2"}},
		{"has is relative and excludes self", map[string]any{"kind": "filter", "locator": map[string]any{"id": "row"}, "has": map[string]any{"text": "已选"}}, []string{"capture:1"}},
		{"hasNot uses real subtree", map[string]any{"kind": "filter", "locator": map[string]any{"id": "row"}, "hasNot": map[string]any{"text": "已选"}}, []string{"capture:3"}},
		{"hasText aggregates captured descendants", map[string]any{"kind": "filter", "locator": map[string]any{"id": "row"}, "hasText": "猫 已选"}, []string{"capture:1"}},
		{"hasNotText", map[string]any{"kind": "filter", "locator": map[string]any{"id": "row"}, "hasNotText": "已选"}, []string{"capture:3"}},
		{"negative nth", map[string]any{"kind": "nth", "locator": map[string]any{"id": "row"}, "index": float64(-1)}, []string{"capture:3"}},
		{"out of range nth", map[string]any{"kind": "nth", "locator": map[string]any{"id": "row"}, "index": 2}, []string{}},
		{"false attribute and empty label retain presence", map[string]any{"nodeId": "capture:1", "selected": false, "label": ""}, []string{"capture:1"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resolved, err := ResolveSelector(observation, test.selector)
			if err != nil || !resolved.Complete || !reflect.DeepEqual(selectorIDs(resolved.Nodes), test.ids) || len(resolved.UnavailableReasons) != 0 {
				t.Fatalf("resolution=%+v error=%v", resolved, err)
			}
		})
	}
}

func TestSelectorUnknownNeverBecomesAbsenceOrNegation(t *testing.T) {
	observation := selectorFixture()
	observation.Tree[0].Children[0].Children[0].Sensitive = true
	tests := []map[string]any{
		{"nodeId": "capture:1", "role": "button"},
		{"kind": "filter", "locator": map[string]any{"nodeId": "capture:1"}, "hasNot": map[string]any{"role": "button"}},
		{"kind": "filter", "locator": map[string]any{"nodeId": "capture:1"}, "hasNotText": "secret"},
		{"kind": "nth", "locator": map[string]any{"role": "button"}, "index": 0},
	}
	for _, selector := range tests {
		resolved, err := ResolveSelector(observation, selector)
		if err != nil || resolved.Complete || len(resolved.Nodes) != 0 || len(resolved.UnavailableReasons) == 0 {
			t.Fatalf("unknown became certainty: selector=%v result=%+v err=%v", selector, resolved, err)
		}
	}
	// An explicitly unavailable core attribute cannot match its redacted marker.
	observation.Tree[1].UnavailableFields = []string{"id"}
	observation.Tree[1].ID = "[masked]"
	resolved, err := ResolveSelector(observation, map[string]any{"id": "[masked]"})
	if err != nil || resolved.Complete || len(resolved.Nodes) > 0 {
		t.Fatal(resolved, err)
	}
	// Kleene logic may still prove a result when unknown facts cannot affect it.
	resolved, err = ResolveSelector(observation, map[string]any{"kind": "or", "locators": []any{map[string]any{"nodeId": "capture:1"}, map[string]any{"nodeId": "capture:1", "role": "button"}}})
	if err != nil || !resolved.Complete || !reflect.DeepEqual(selectorIDs(resolved.Nodes), []string{"capture:1"}) {
		t.Fatal(resolved, err)
	}
	resolved, err = ResolveSelector(selectorFixture(), map[string]any{"kind": "and", "locators": []any{map[string]any{"id": "missing"}, map[string]any{"role": "button"}}})
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 0 {
		t.Fatal(resolved, err)
	}
}

func TestSelectorFlatAndIncompleteScopesAreExplicit(t *testing.T) {
	observation := selectorFixture()
	observation.TreeComplete = nil
	resolved, err := ResolveSelector(observation, map[string]any{"id": "row"})
	if err != nil || resolved.Complete || len(resolved.Nodes) != 2 {
		t.Fatal("partial positive matches lost or promoted", resolved, err)
	}
	resolved, err = ResolveSelector(observation, map[string]any{"nodeId": "capture:1"})
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 {
		t.Fatal("capture-local identity is not an unbounded search", resolved, err)
	}
	observation.TreeStructure = "flat"
	observation.Tree = []contracts.UINode{observation.Tree[1]}
	observation.TreeComplete = selectorBool(true)
	resolved, err = ResolveSelector(observation, map[string]any{"id": "outside"})
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 {
		t.Fatal("global lookup was disabled for flat captures", resolved, err)
	}
	for _, selector := range []map[string]any{
		{"kind": "descendant", "ancestor": map[string]any{"id": "outside"}, "locator": map[string]any{"text": "已选"}},
		{"kind": "filter", "locator": map[string]any{"id": "outside"}, "hasNot": map[string]any{"text": "missing"}},
	} {
		if _, err := ResolveSelector(observation, selector); !errors.Is(err, ErrUIHierarchyUnavailable) {
			t.Fatal("flat tree invented ancestry", err)
		}
	}
}

func TestSelectorRejectsUnboundedOrDivergentExpressions(t *testing.T) {
	for _, value := range []any{
		map[string]any{}, map[string]any{"id": "x", "fallback": true},
		map[string]any{"text": map[string]any{"mode": "regex", "pattern": "(?=x)"}},
		map[string]any{"text": map[string]any{"mode": "regex", "pattern": "(x)\\1"}},
		map[string]any{"text": map[string]any{"mode": "regex", "pattern": "x", "flags": "g"}},
		map[string]any{"kind": "filter", "locator": map[string]any{"id": "x"}},
		map[string]any{"kind": "nth", "locator": map[string]any{"id": "x"}, "index": 0.5},
	} {
		if err := ValidateSelector(value); err == nil {
			t.Fatal("invalid expression accepted", value)
		}
	}
	if _, err := ResolveSelector(selectorFixture(), map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "missing"}, "locator": map[string]any{"text": map[string]any{"mode": "regex", "pattern": "(?=x)"}}}); err == nil || err.Error() != "SELECTOR_REGEX_INVALID" {
		t.Fatal("missing ancestor bypassed canonical expression validation", err)
	}
	var deep any = map[string]any{"id": "x"}
	for i := 0; i < contracts.SelectorDepth; i++ {
		deep = map[string]any{"kind": "nth", "locator": deep, "index": 0}
	}
	if err := ValidateSelector(deep); err == nil || err.Error() != "SELECTOR_EXPRESSION_BUDGET" {
		t.Fatal(err)
	}
	cycle := map[string]any{"kind": "nth", "index": 0}
	cycle["locator"] = cycle
	if err := ValidateSelector(cycle); err == nil || err.Error() != "SELECTOR_EXPRESSION_BUDGET" {
		t.Fatal(err)
	}
	groups := []any{}
	for group := 0; group < 5; group++ {
		leaves := []any{}
		for i := 0; i < 16; i++ {
			leaves = append(leaves, map[string]any{"id": "x"})
		}
		groups = append(groups, map[string]any{"kind": "or", "locators": leaves})
	}
	if err := ValidateSelector(map[string]any{"kind": "or", "locators": groups}); err == nil || err.Error() != "SELECTOR_EXPRESSION_BUDGET" {
		t.Fatal(err)
	}
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: selectorBool(true)}
	for i := 0; i < 10000; i++ {
		observation.Tree = append(observation.Tree, contracts.UINode{NodeID: fmt.Sprint(i), Enabled: true})
	}
	resolved, err := ResolveSelector(observation, map[string]any{"kind": "filter", "locator": map[string]any{"enabled": true}, "has": map[string]any{"id": "missing"}})
	if err == nil || err.Error() != "SELECTOR_EVALUATION_BUDGET" || len(resolved.Nodes) != 0 {
		t.Fatal("relation scans escaped work budget", err)
	}
	text := strings.Repeat("a", 16000)
	observation.Tree = observation.Tree[:5000]
	for i := range observation.Tree {
		observation.Tree[i].Text = text
	}
	resolved, err = ResolveSelector(observation, map[string]any{"text": map[string]any{"mode": "contains", "value": "a"}})
	if err == nil || err.Error() != "SELECTOR_EVALUATION_BUDGET" || len(resolved.Nodes) != 0 {
		t.Fatal("text scans escaped byte budget", err)
	}
}

type selectorInputProvider struct {
	providers.Provider
	commands []contracts.NativeCommand
	complete *bool
}

func (p *selectorInputProvider) Observe(ctx context.Context, device contracts.Device) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, device)
	if err != nil {
		return observation, err
	}
	observation.TreeComplete = p.complete
	var capture contracts.NativeCaptureEvidence
	if err := contracts.DecodeJSON(observation.Capture, &capture); err != nil {
		return observation, err
	}
	for _, tree := range [][]contracts.UINode{observation.Tree, capture.PeerTree} {
		for index := range tree {
			tree[index].NodeID = "capture:" + observation.CaptureSeq + ":" + tree[index].ID
		}
	}
	observation.Capture, err = json.Marshal(capture)
	return observation, err
}
func (p *selectorInputProvider) Input(ctx context.Context, device contracts.Device, command contracts.NativeCommand) (contracts.Receipt, error) {
	p.commands = append(p.commands, command)
	return p.Provider.Input(ctx, device, command)
}

func TestInputResolvesOnlyFirstAdmissionAndNarrowsNativeTarget(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(fmt.Sprint("unknown=", unknown), func(t *testing.T) {
			a, base, hold := setup(t)
			provider := &selectorInputProvider{Provider: base, complete: selectorBool(true)}
			a.providers[base.Platform()] = provider
			ctx := context.Background()
			observation, err := a.Observe(ctx, "w", hold.HoldID)
			if err != nil {
				t.Fatal(err)
			}
			if unknown {
				if err := base.SetInputFault("selector-input", "disconnect"); err != nil {
					t.Fatal(err)
				}
			}
			selector := map[string]any{"kind": "and", "locators": []any{map[string]any{"id": "login"}, map[string]any{"text": map[string]any{"mode": "regex", "pattern": "^登录$"}}}}
			params := map[string]any{"app": "dev.vilox.fixture", "selector": selector}
			before, _ := json.Marshal(params)
			input, err := a.Input(ctx, "w", hold.HoldID, "", "selector-input", "tap", params, observation.ObsID)
			if unknown {
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != "INPUT_UNCERTAIN" {
					t.Fatal(input, err)
				}
			} else if err != nil || input.Settlement != "settled_ok" {
				t.Fatal(input, err)
			}
			if len(provider.commands) != 1 {
				t.Fatal(provider.commands)
			}
			wire := provider.commands[0].Params["selector"].(map[string]any)
			if len(wire) != 1 || wire["nodeId"] != "capture:"+observation.CaptureSeq+":login" {
				t.Fatal("native received author expression or a different capture", wire)
			}
			after, _ := json.Marshal(params)
			if string(before) != string(after) {
				t.Fatal("author params mutated")
			}
			originalHash := input.PayloadHash
			audit, _ := json.Marshal(input.Payload)
			if string(audit) != string(before) {
				t.Fatal("native narrowing changed the authored audit payload", string(audit))
			}
			// Make a fresh resolution impossible. A repeated inputId is a query of
			// the original fact, even after observation expiry or an unknown fence.
			observation.Tree = nil
			observation.TreeComplete = nil
			observation.TreeStructure = ""
			if err := a.Store.Put(ctx, "observation", observation.ObsID, "w", observation); err != nil {
				t.Fatal(err)
			}
			again, err := a.Input(ctx, "w", hold.HoldID, "", "selector-input", "tap", params, observation.ObsID)
			if unknown {
				var failure *Error
				if !errors.As(err, &failure) || failure.Code != "INPUT_UNCERTAIN" {
					t.Fatal(again, err)
				}
			} else if err != nil || again.Receipt.Seq != input.Receipt.Seq {
				t.Fatal(again, err)
			}
			if again.PayloadHash != originalHash || len(provider.commands) != 1 {
				t.Fatal("input was resolved/dispatched again", again, provider.commands)
			}
		})
	}
}

type selectorCompletenessProvider struct {
	providers.Provider
	values []*bool
	reads  int
}

func (p *selectorCompletenessProvider) Observe(ctx context.Context, device contracts.Device) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, device)
	if err != nil {
		return observation, err
	}
	observation.TreeComplete = p.values[p.reads%len(p.values)]
	p.reads++
	return observation, nil
}

func TestObservationPreservesProducerCompletenessWithoutDefault(t *testing.T) {
	for _, values := range [][]*bool{{nil, nil}, {selectorBool(false), selectorBool(false)}, {selectorBool(true), selectorBool(true)}, {selectorBool(true), selectorBool(false)}, {nil, selectorBool(true)}} {
		a, base, hold := setup(t)
		provider := &selectorCompletenessProvider{Provider: base, values: values}
		a.providers[base.Platform()] = provider
		for index, want := range values {
			observation, err := a.Observe(context.Background(), "w", hold.HoldID)
			if err != nil || (observation.TreeComplete == nil) != (want == nil) || want != nil && *observation.TreeComplete != *want {
				t.Fatal("independent capture lost its own completeness", index, observation, err)
			}
			var saved contracts.Observation
			if _, err := a.Store.GetInWorkspace(context.Background(), "observation", observation.ObsID, "w", &saved); err != nil || (saved.TreeComplete == nil) != (want == nil) || want != nil && *saved.TreeComplete != *want {
				t.Fatal(saved, err)
			}
		}
		if provider.reads != len(values) {
			t.Fatal("completeness caused hidden extra capture", provider.reads)
		}
	}
}

func TestInputUnavailableSelectorIsRejectedBeforeAdmission(t *testing.T) {
	a, base, hold := setup(t)
	provider := &selectorInputProvider{Provider: base}
	a.providers[base.Platform()] = provider
	ctx := context.Background()
	observation, err := a.Observe(ctx, "w", hold.HoldID)
	if err != nil {
		t.Fatal(err)
	}
	input, err := a.Input(ctx, "w", hold.HoldID, "", "unavailable-target", "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}, observation.ObsID)
	var failure *Error
	if !errors.As(err, &failure) || !failure.NotAdmitted || failure.Code != ErrSelectorFactsUnavailable.Error() || input.InputID != "" || len(provider.commands) != 0 {
		t.Fatal(input, err, provider.commands)
	}
	inputs, err := a.Inputs(ctx, hold.OwnerID)
	if err != nil || len(inputs) != 0 {
		t.Fatal("unavailable selector created an input fact", inputs, err)
	}
}
