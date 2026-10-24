package selector

import (
	"reflect"
	"testing"
)

func TestAttributesWalksEveryCompiledSelectorBranch(t *testing.T) {
	query := map[string]any{"kind": "filter", "locator": map[string]any{"kind": "and", "locators": []any{
		map[string]any{"id": "row"}, map[string]any{"kind": "or", "locators": []any{
			map[string]any{"text": "first"}, map[string]any{"kind": "descendant", "ancestor": map[string]any{"label": "container"}, "locator": map[string]any{"kind": "nth", "index": 0, "locator": map[string]any{"focused": false}}},
		}},
	}}, "hasNot": map[string]any{"clickable": false}, "has": map[string]any{"class": "label"}, "hasNotText": "hidden"}
	got, err := Attributes(query)
	want := []string{"class", "clickable", "focused", "id", "label", "text"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, want, err)
	}
	for _, invalid := range []any{nil, map[string]any{"clickable": "false"}, map[string]any{"kind": "filter", "locator": map[string]any{"id": "row"}}, map[string]any{"unknown": true}} {
		if _, err := Attributes(invalid); err == nil {
			t.Fatalf("accepted invalid AST: %#v", invalid)
		}
	}
}
