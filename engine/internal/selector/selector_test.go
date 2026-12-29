package selector

import (
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func hierarchicalObservation(tree []contracts.UINode, complete bool) contracts.Observation {
	return contracts.Observation{
		TreeStructure: "hierarchical",
		TreeComplete:  &complete,
		Tree:          tree,
	}
}

func sortedNodeIDs(nodes []contracts.UINode) []string {
	ids := make([]string, len(nodes))
	for index, node := range nodes {
		ids[index] = node.NodeID
	}
	sort.Strings(ids)
	return ids
}

func relationTree() []contracts.UINode {
	return []contracts.UINode{
		{
			NodeID:    "root",
			Clickable: true,
			Children: []contracts.UINode{
				{
					NodeID:    "card-a",
					ID:        "card-a",
					Clickable: true,
					Children: []contracts.UINode{
						{
							NodeID: "wrap-a",
							Children: []contracts.UINode{
								{NodeID: "title-a", Text: "Delete"},
							},
						},
					},
				},
				{
					NodeID:    "card-b",
					ID:        "card-b",
					Clickable: true,
					Children: []contracts.UINode{
						{
							NodeID: "wrap-b",
							Children: []contracts.UINode{
								{NodeID: "title-b", Text: "Delete"},
							},
						},
					},
				},
			},
		},
	}
}

func siblingTree() []contracts.UINode {
	return []contracts.UINode{
		{
			NodeID: "root",
			Children: []contracts.UINode{
				{
					NodeID: "list",
					Children: []contracts.UINode{
						{NodeID: "item-1", Text: "Row", Clickable: true},
						{NodeID: "item-2", Text: "Row"},
						{NodeID: "item-3", Text: "Row", Clickable: true},
						{NodeID: "item-4", Text: "Row"},
					},
				},
				{
					NodeID: "other",
					Children: []contracts.UINode{
						{NodeID: "stray", Text: "Row"},
					},
				},
			},
		},
	}
}

func TestResolveAncestorRelation(t *testing.T) {
	observation := hierarchicalObservation(relationTree(), true)
	tests := []struct {
		name     string
		selector map[string]any
		want     []string
	}{
		{
			name: "nearest clickable ancestor",
			selector: map[string]any{
				"kind":    "ancestor",
				"locator": map[string]any{"nodeId": "title-a"},
				"match":   map[string]any{"clickable": true},
				"index":   0,
			},
			want: []string{"card-a"},
		},
		{
			name: "second clickable ancestor",
			selector: map[string]any{
				"kind":    "ancestor",
				"locator": map[string]any{"nodeId": "title-a"},
				"match":   map[string]any{"clickable": true},
				"index":   1,
			},
			want: []string{"root"},
		},
		{
			name: "direct parent without match",
			selector: map[string]any{
				"kind":    "ancestor",
				"locator": map[string]any{"nodeId": "title-a"},
				"index":   0,
			},
			want: []string{"wrap-a"},
		},
		{
			name: "all ancestors",
			selector: map[string]any{
				"kind":    "ancestor",
				"locator": map[string]any{"nodeId": "title-a"},
			},
			want: []string{"card-a", "root", "wrap-a"},
		},
		{
			name: "ambiguous anchors resolve independently",
			selector: map[string]any{
				"kind":    "ancestor",
				"locator": map[string]any{"text": "Delete"},
				"match":   map[string]any{"clickable": true},
				"index":   0,
			},
			want: []string{"card-a", "card-b"},
		},
		{
			name: "missing anchor",
			selector: map[string]any{
				"kind":    "ancestor",
				"locator": map[string]any{"text": "Missing"},
			},
			want: []string{},
		},
		{
			name: "missing matching ancestor",
			selector: map[string]any{
				"kind":    "ancestor",
				"locator": map[string]any{"nodeId": "title-a"},
				"match":   map[string]any{"id": "card-z"},
			},
			want: []string{},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resolution, err := Resolve(observation, test.selector)
			if err != nil {
				t.Fatalf("Resolve() error = %v", err)
			}
			if !resolution.Complete {
				t.Fatalf("Resolve() Complete = false, reasons = %v", resolution.UnavailableReasons)
			}
			if got := sortedNodeIDs(resolution.Nodes); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("Resolve() nodes = %v, want %v", got, test.want)
			}
		})
	}
}

func TestResolveSiblingRelation(t *testing.T) {
	observation := hierarchicalObservation(siblingTree(), true)
	tests := []struct {
		name     string
		selector map[string]any
		want     []string
	}{
		{
			name: "next following sibling",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"nodeId": "item-1"},
				"direction": "following",
				"index":     0,
			},
			want: []string{"item-2"},
		},
		{
			name: "second following sibling",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"nodeId": "item-1"},
				"direction": "following",
				"index":     1,
			},
			want: []string{"item-3"},
		},
		{
			name: "last following sibling",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"nodeId": "item-1"},
				"direction": "following",
				"index":     -1,
			},
			want: []string{"item-4"},
		},
		{
			name: "nearest preceding sibling",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"nodeId": "item-3"},
				"direction": "preceding",
				"index":     0,
			},
			want: []string{"item-2"},
		},
		{
			name: "second preceding sibling",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"nodeId": "item-3"},
				"direction": "preceding",
				"index":     1,
			},
			want: []string{"item-1"},
		},
		{
			name: "all preceding siblings",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"nodeId": "item-4"},
				"direction": "preceding",
			},
			want: []string{"item-1", "item-2", "item-3"},
		},
		{
			name: "matching following sibling",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"nodeId": "item-1"},
				"direction": "following",
				"match":     map[string]any{"clickable": true},
				"index":     0,
			},
			want: []string{"item-3"},
		},
		{
			name: "ambiguous anchors",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"text": "Row"},
				"direction": "following",
				"index":     0,
			},
			want: []string{"item-2", "item-3", "item-4"},
		},
		{
			name: "missing following sibling",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"nodeId": "item-4"},
				"direction": "following",
				"index":     0,
			},
			want: []string{},
		},
		{
			name: "missing preceding sibling",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"nodeId": "item-1"},
				"direction": "preceding",
				"index":     0,
			},
			want: []string{},
		},
		{
			name: "missing anchor",
			selector: map[string]any{
				"kind":      "sibling",
				"locator":   map[string]any{"text": "Missing"},
				"direction": "following",
			},
			want: []string{},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resolution, err := Resolve(observation, test.selector)
			if err != nil {
				t.Fatalf("Resolve() error = %v", err)
			}
			if !resolution.Complete {
				t.Fatalf("Resolve() Complete = false, reasons = %v", resolution.UnavailableReasons)
			}
			if got := sortedNodeIDs(resolution.Nodes); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("Resolve() nodes = %v, want %v", got, test.want)
			}
		})
	}
}

func TestResolveChildRelationWithPerParentIndex(t *testing.T) {
	tree := []contracts.UINode{
		{
			NodeID: "root",
			Children: []contracts.UINode{
				{
					NodeID: "group-a",
					ID:     "group-a",
					Children: []contracts.UINode{
						{NodeID: "a-item-1", Text: "Item"},
						{NodeID: "a-item-2", Text: "Item"},
					},
				},
				{
					NodeID: "group-b",
					ID:     "group-b",
					Children: []contracts.UINode{
						{NodeID: "b-item-1", Text: "Item"},
						{NodeID: "b-item-2", Text: "Item"},
					},
				},
			},
		},
	}
	observation := hierarchicalObservation(tree, true)
	selector := map[string]any{
		"kind":    "child",
		"parent":  map[string]any{"kind": "or", "locators": []any{map[string]any{"id": "group-a"}, map[string]any{"id": "group-b"}}},
		"locator": map[string]any{"text": "Item"},
		"index":   1,
	}
	resolution, err := Resolve(observation, selector)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if !resolution.Complete {
		t.Fatalf("Resolve() Complete = false, reasons = %v", resolution.UnavailableReasons)
	}
	want := []string{"a-item-2", "b-item-2"}
	if got := sortedNodeIDs(resolution.Nodes); !reflect.DeepEqual(got, want) {
		t.Fatalf("Resolve() nodes = %v, want %v", got, want)
	}
}

func TestResolveRelationHierarchyCompleteAndUnknown(t *testing.T) {
	ancestorSelector := map[string]any{
		"kind":    "ancestor",
		"locator": map[string]any{"nodeId": "title-a"},
		"index":   0,
	}
	t.Run("flat hierarchy unavailable", func(t *testing.T) {
		observation := contracts.Observation{
			TreeStructure: "flat",
			TreeComplete:  new(bool),
			Tree:          []contracts.UINode{{NodeID: "root"}},
		}
		*observation.TreeComplete = true
		if _, err := Resolve(observation, ancestorSelector); !errors.Is(err, ErrHierarchyUnavailable) {
			t.Fatalf("Resolve() error = %v, want %v", err, ErrHierarchyUnavailable)
		}
	})
	t.Run("incomplete hierarchy", func(t *testing.T) {
		resolution, err := Resolve(hierarchicalObservation(relationTree(), false), ancestorSelector)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		if resolution.Complete {
			t.Fatalf("Resolve() Complete = true, want false")
		}
		if len(resolution.Nodes) != 0 {
			t.Fatalf("Resolve() returned unverified indexed nodes: %v", sortedNodeIDs(resolution.Nodes))
		}
		found := false
		for _, reason := range resolution.UnavailableReasons {
			if reason == "HIERARCHY_SCOPE_INCOMPLETE" {
				found = true
			}
		}
		if !found {
			t.Fatalf("Resolve() unavailable reasons = %v, want HIERARCHY_SCOPE_INCOMPLETE", resolution.UnavailableReasons)
		}
	})
	t.Run("unindexed relation reports known nodes but stays incomplete", func(t *testing.T) {
		selector := map[string]any{
			"kind":    "ancestor",
			"locator": map[string]any{"nodeId": "title-a"},
		}
		resolution, err := Resolve(hierarchicalObservation(relationTree(), false), selector)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		if resolution.Complete {
			t.Fatalf("Resolve() Complete = true, want false")
		}
		want := []string{"card-a", "root", "wrap-a"}
		if got := sortedNodeIDs(resolution.Nodes); !reflect.DeepEqual(got, want) {
			t.Fatalf("Resolve() nodes = %v, want %v", got, want)
		}
	})
	t.Run("missing fact makes matching ancestor ambiguous", func(t *testing.T) {
		tree := relationTree()
		tree[0].Children[0].UnavailableFields = []string{"clickable"}
		selector := map[string]any{
			"kind":    "ancestor",
			"locator": map[string]any{"nodeId": "title-a"},
			"match":   map[string]any{"clickable": true},
			"index":   0,
		}
		resolution, err := Resolve(hierarchicalObservation(tree, true), selector)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		if resolution.Complete {
			t.Fatalf("Resolve() Complete = true, want false")
		}
		if len(resolution.Nodes) != 0 {
			t.Fatalf("Resolve() nodes = %v, want none", sortedNodeIDs(resolution.Nodes))
		}
		reasonFound := false
		for _, reason := range resolution.UnavailableReasons {
			if reason == "ATTRIBUTE_UNAVAILABLE:clickable" {
				reasonFound = true
			}
		}
		if !reasonFound {
			t.Fatalf("Resolve() unavailable reasons = %v, want ATTRIBUTE_UNAVAILABLE:clickable", resolution.UnavailableReasons)
		}
	})
	t.Run("missing completeness flag is unknown", func(t *testing.T) {
		observation := hierarchicalObservation(relationTree(), true)
		observation.TreeComplete = nil
		resolution, err := Resolve(observation, ancestorSelector)
		if err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		if resolution.Complete {
			t.Fatalf("Resolve() Complete = true, want false")
		}
	})
}

func TestResolveNthOverRelation(t *testing.T) {
	selector := map[string]any{
		"kind": "nth",
		"locator": map[string]any{
			"kind":      "sibling",
			"locator":   map[string]any{"nodeId": "item-1"},
			"direction": "following",
		},
		"index": 1,
	}
	resolution, err := Resolve(hierarchicalObservation(siblingTree(), true), selector)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if !resolution.Complete {
		t.Fatalf("Resolve() Complete = false, reasons = %v", resolution.UnavailableReasons)
	}
	if got := sortedNodeIDs(resolution.Nodes); !reflect.DeepEqual(got, []string{"item-3"}) {
		t.Fatalf("Resolve() nodes = %v, want [item-3]", got)
	}
}

func TestCanonicalizeRelationSelectors(t *testing.T) {
	ancestor := map[string]any{
		"kind": "ancestor",
		"locator": map[string]any{
			"text": map[string]any{"contains": "Del"},
		},
		"match": map[string]any{
			"label": map[string]any{"contains": "row"},
		},
		"index": 0,
	}
	canonical, err := Canonicalize(ancestor)
	if err != nil {
		t.Fatalf("Canonicalize(ancestor) error = %v", err)
	}
	canonicalAncestor := canonical.(map[string]any)
	locator := canonicalAncestor["locator"].(map[string]any)
	text := locator["text"].(map[string]any)
	if text["mode"] != "contains" || text["value"] != "Del" {
		t.Fatalf("canonical locator text = %#v", text)
	}
	match := canonicalAncestor["match"].(map[string]any)
	label := match["label"].(map[string]any)
	if label["mode"] != "contains" || label["value"] != "row" {
		t.Fatalf("canonical match label = %#v", label)
	}

	sibling := map[string]any{
		"kind":      "sibling",
		"locator":   map[string]any{"text": map[string]any{"contains": "Row"}},
		"direction": "following",
		"match":     map[string]any{"hint": map[string]any{"contains": "Next"}},
		"index":     1,
	}
	canonicalSiblingAny, err := Canonicalize(sibling)
	if err != nil {
		t.Fatalf("Canonicalize(sibling) error = %v", err)
	}
	canonicalSibling := canonicalSiblingAny.(map[string]any)
	siblingText := canonicalSibling["locator"].(map[string]any)["text"].(map[string]any)
	if siblingText["mode"] != "contains" || siblingText["value"] != "Row" {
		t.Fatalf("canonical sibling text = %#v", siblingText)
	}
	siblingHint := canonicalSibling["match"].(map[string]any)["hint"].(map[string]any)
	if siblingHint["mode"] != "contains" || siblingHint["value"] != "Next" {
		t.Fatalf("canonical sibling hint = %#v", siblingHint)
	}

	resolveInput := map[string]any{
		"kind": "ancestor",
		"locator": map[string]any{
			"text": map[string]any{"contains": "Del"},
		},
		"match": map[string]any{"clickable": true},
		"index": 0,
	}
	canonicalResolve, err := Canonicalize(resolveInput)
	if err != nil {
		t.Fatalf("Canonicalize(resolve input) error = %v", err)
	}
	resolution, err := Resolve(hierarchicalObservation(relationTree(), true), canonicalResolve)
	if err != nil {
		t.Fatalf("Resolve(canonical) error = %v", err)
	}
	if !resolution.Complete {
		t.Fatalf("Resolve(canonical) Complete = false, reasons = %v", resolution.UnavailableReasons)
	}
	if got := sortedNodeIDs(resolution.Nodes); !reflect.DeepEqual(got, []string{"card-a", "card-b"}) {
		t.Fatalf("Resolve(canonical) nodes = %v, want [card-a card-b]", got)
	}

	invalidDirection := map[string]any{
		"kind":      "sibling",
		"locator":   map[string]any{"text": "Row"},
		"direction": "sideways",
	}
	if _, err := Canonicalize(invalidDirection); err == nil || err.Error() != "SELECTOR_DIRECTION_INVALID" {
		t.Fatalf("Canonicalize(invalid direction) error = %v", err)
	}
	invalidIndex := map[string]any{
		"kind":    "ancestor",
		"locator": map[string]any{"text": "Row"},
		"index":   10001,
	}
	if _, err := Canonicalize(invalidIndex); err == nil || err.Error() != "SELECTOR_INDEX_INVALID" {
		t.Fatalf("Canonicalize(invalid index) error = %v", err)
	}
}
