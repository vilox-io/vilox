package selector

import (
	"reflect"
	"testing"
)

func TestInputGuardPreservesSelectorDependenciesAndCapturedTargetIntent(t *testing.T) {
	for _, item := range []struct {
		query  any
		kind   string
		fields []string
	}{
		{map[string]any{"id": "action"}, "selector", []string{"id"}},
		{map[string]any{"id": "action", "text": map[string]any{"mode": "regex", "pattern": "ready"}}, "selector", []string{"id", "text"}},
		{map[string]any{"kind": "and", "locators": []any{map[string]any{"id": "toggle"}, map[string]any{"checked": false}}}, "selector", []string{"checked", "id"}},
		{map[string]any{"nodeId": "captured:4"}, "snapshot", nil},
		{map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "pane"}, "locator": map[string]any{"text": "row"}}, "snapshot", nil},
	} {
		plan, err := InputGuard(item.query)
		if err != nil || plan.Kind != item.kind || !reflect.DeepEqual(plan.Fields, item.fields) {
			t.Fatal(item.query, plan, err)
		}
	}
}
