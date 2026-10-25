package selector

import "dev.vilox/engine/internal/contracts"

// InputGuard preserves the original target intent after Engine resolves its
// selector to a native capture ID. A captured or structural target retains
// snapshot checks; a flat selector carries its explicit field dependencies.
func InputGuard(query any) (contracts.NativeTargetGuard, error) {
	attributes, err := Attributes(query)
	if err != nil {
		return contracts.NativeTargetGuard{}, err
	}
	if !sameNodeInput(query) {
		return contracts.NativeTargetGuard{Kind: "snapshot"}, nil
	}
	return contracts.NativeTargetGuard{Kind: "selector", Fields: attributes}, nil
}

// Shape was already validated by Attributes. Boolean combinations constrain
// the same selected node; ancestry/filter/index operations also depend on the
// surrounding capture and keep the snapshot binding.
func sameNodeInput(query any) bool {
	object, ok := query.(map[string]any)
	if !ok || object["nodeId"] != nil {
		return false
	}
	switch object["kind"] {
	case nil:
		return true
	case "and", "or":
		for _, child := range object["locators"].([]any) {
			if !sameNodeInput(child) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
