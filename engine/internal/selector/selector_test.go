package selector

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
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
	}, Projection: "combined"}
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
			resolved, err := Resolve(observation, test.selector)
			if err != nil || !resolved.Complete || !reflect.DeepEqual(selectorIDs(resolved.Nodes), test.ids) || len(resolved.UnavailableReasons) != 0 {
				t.Fatalf("resolution=%+v error=%v", resolved, err)
			}
		})
	}
}

func TestSelectorUnknownNeverBecomesAbsenceOrNegation(t *testing.T) {
	observation := selectorFixture()
	observation.Tree[0].Children[0].Children[0].UnavailableFields = []string{"text"}
	tests := []map[string]any{
		{"nodeId": "capture:1", "role": "button"},
		{"kind": "filter", "locator": map[string]any{"nodeId": "capture:1"}, "hasNot": map[string]any{"role": "button"}},
		{"kind": "filter", "locator": map[string]any{"nodeId": "capture:1"}, "hasNotText": "secret"},
		{"kind": "nth", "locator": map[string]any{"role": "button"}, "index": 0},
	}
	for _, selector := range tests {
		resolved, err := Resolve(observation, selector)
		if err != nil || resolved.Complete || len(resolved.Nodes) != 0 || len(resolved.UnavailableReasons) == 0 {
			t.Fatalf("unknown became certainty: selector=%v result=%+v err=%v", selector, resolved, err)
		}
	}
	// An explicitly unavailable core attribute cannot match its redacted marker.
	observation.Tree[1].UnavailableFields = []string{"id"}
	observation.Tree[1].ID = "[masked]"
	resolved, err := Resolve(observation, map[string]any{"id": "[masked]"})
	if err != nil || resolved.Complete || len(resolved.Nodes) > 0 {
		t.Fatal(resolved, err)
	}
	// Kleene logic may still prove a result when unknown facts cannot affect it.
	resolved, err = Resolve(observation, map[string]any{"kind": "or", "locators": []any{map[string]any{"nodeId": "capture:1"}, map[string]any{"nodeId": "capture:1", "role": "button"}}})
	if err != nil || !resolved.Complete || !reflect.DeepEqual(selectorIDs(resolved.Nodes), []string{"capture:1"}) {
		t.Fatal(resolved, err)
	}
	resolved, err = Resolve(selectorFixture(), map[string]any{"kind": "and", "locators": []any{map[string]any{"id": "missing"}, map[string]any{"role": "button"}}})
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 0 {
		t.Fatal(resolved, err)
	}
}

func TestSelectorFlatAndIncompleteScopesAreExplicit(t *testing.T) {
	observation := selectorFixture()
	observation.TreeComplete = nil
	resolved, err := Resolve(observation, map[string]any{"id": "row"})
	if err != nil || resolved.Complete || len(resolved.Nodes) != 2 {
		t.Fatal("partial positive matches lost or promoted", resolved, err)
	}
	resolved, err = Resolve(observation, map[string]any{"nodeId": "capture:1"})
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 {
		t.Fatal("capture-local identity is not an unbounded search", resolved, err)
	}
	observation.TreeStructure = "flat"
	observation.Tree = []contracts.UINode{observation.Tree[1]}
	observation.TreeComplete = selectorBool(true)
	resolved, err = Resolve(observation, map[string]any{"id": "outside"})
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 {
		t.Fatal("global lookup was disabled for flat captures", resolved, err)
	}
	for _, selector := range []map[string]any{
		{"kind": "descendant", "ancestor": map[string]any{"id": "outside"}, "locator": map[string]any{"text": "已选"}},
		{"kind": "filter", "locator": map[string]any{"id": "outside"}, "hasNot": map[string]any{"text": "missing"}},
	} {
		if _, err := Resolve(observation, selector); !errors.Is(err, ErrHierarchyUnavailable) {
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
		if err := Validate(value); err == nil {
			t.Fatal("invalid expression accepted", value)
		}
	}
	if _, err := Resolve(selectorFixture(), map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "missing"}, "locator": map[string]any{"text": map[string]any{"mode": "regex", "pattern": "(?=x)"}}}); err == nil || err.Error() != "SELECTOR_REGEX_INVALID" {
		t.Fatal("missing ancestor bypassed canonical expression validation", err)
	}
	var deep any = map[string]any{"id": "x"}
	for i := 0; i < contracts.SelectorDepth; i++ {
		deep = map[string]any{"kind": "nth", "locator": deep, "index": 0}
	}
	if err := Validate(deep); err == nil || err.Error() != "SELECTOR_EXPRESSION_BUDGET" {
		t.Fatal(err)
	}
	cycle := map[string]any{"kind": "nth", "index": 0}
	cycle["locator"] = cycle
	if err := Validate(cycle); err == nil || err.Error() != "SELECTOR_EXPRESSION_BUDGET" {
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
	if err := Validate(map[string]any{"kind": "or", "locators": groups}); err == nil || err.Error() != "SELECTOR_EXPRESSION_BUDGET" {
		t.Fatal(err)
	}
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: selectorBool(true), Projection: "combined"}
	for i := 0; i < 10000; i++ {
		observation.Tree = append(observation.Tree, contracts.UINode{NodeID: fmt.Sprint(i), Enabled: true})
	}
	resolved, err := Resolve(observation, map[string]any{"kind": "filter", "locator": map[string]any{"enabled": true}, "has": map[string]any{"id": "missing"}})
	if err == nil || err.Error() != "SELECTOR_EVALUATION_BUDGET" || len(resolved.Nodes) != 0 {
		t.Fatal("relation scans escaped work budget", err)
	}
	text := strings.Repeat("a", 16000)
	observation.Tree = observation.Tree[:5000]
	for i := range observation.Tree {
		observation.Tree[i].Text = text
	}
	resolved, err = Resolve(observation, map[string]any{"text": map[string]any{"mode": "contains", "value": "a"}})
	if err == nil || err.Error() != "SELECTOR_EVALUATION_BUDGET" || len(resolved.Nodes) != 0 {
		t.Fatal("text scans escaped byte budget", err)
	}
}
