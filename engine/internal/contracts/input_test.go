package contracts

import "testing"

func TestInputSchemaRejectsMalformedAndUnknownFields(t *testing.T) {
	for _, params := range []map[string]any{
		{"app": "example.app", "x": true, "y": 1},
		{"app": "example.app", "selector": map[string]any{}},
		{"app": "example.app", "selector": map[string]any{"id": "button"}, "extra": true},
		{"app": "example.app", "x": -1, "y": 1},
	} {
		if err := Validate("input:tap", params); err == nil {
			t.Fatal("malformed input accepted", params)
		}
	}
	if err := Validate("input:tap", map[string]any{"app": "example.app", "selector": map[string]any{"id": "button"}}); err != nil {
		t.Fatal(err)
	}
}
