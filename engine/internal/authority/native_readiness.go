package authority

import (
	"sort"

	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

// Native candidates do not grant input authority. iOS omits expensive hit-point
// clickability from its readiness sample; an expression requesting that fact
// chooses retained complete reads before the first read, never on read failure.
type nativeReadiness struct {
	complete      bool
	omitClickable bool
	fields        []string
	snapshot      bool
}

func (s *nativeScope) readiness(queries []any, attributes ...string) (nativeReadiness, error) {
	snapshot := false
	fields := map[string]bool{"id": true, "class": true, "package": true, "bounds": true,
		"enabled": true, "visible": true, "clickable": true, "editable": true, "inputProtection": true}
	needsClickable := containsString(attributes, "clickable")
	for _, query := range queries {
		dependencies, err := uiselect.Attributes(query)
		if err != nil {
			return nativeReadiness{}, err
		}
		needsClickable = needsClickable || containsString(dependencies, "clickable")
		guard, err := uiselect.InputGuard(query)
		if err != nil {
			return nativeReadiness{}, err
		}
		if guard.Kind == "snapshot" {
			snapshot = true
		}
		for _, name := range guard.Fields {
			fields[name] = true
		}
	}
	for _, name := range attributes {
		fields[name] = true
	}
	policy := nativeReadiness{snapshot: snapshot, complete: s.device.Platform == "ios" && needsClickable, omitClickable: s.device.Platform == "ios" && !needsClickable}
	for name := range fields {
		policy.fields = append(policy.fields, name)
	}
	sort.Strings(policy.fields)
	return policy, nil
}

// Only the original selector's dependencies and physical target conditions
// need to remain stable. Predicates still inspect the complete native facts;
// omitting a fact from this comparison never asserts it is known or false.
func (p nativeReadiness) signatureNode(node contracts.UINode) any {
	if p.snapshot {
		node.NodeID = ""
		node.Children = nil
		if p.omitClickable {
			node.Clickable = false
			fields := make([]string, 0, len(node.UnavailableFields))
			for _, field := range node.UnavailableFields {
				if field != "clickable" {
					fields = append(fields, field)
				}
			}
			node.UnavailableFields = fields
		}
		return node
	}
	result := make(map[string]any, len(p.fields))
	for _, name := range p.fields {
		if p.omitClickable && name == "clickable" {
			continue
		}
		value, available := uiselect.Attribute(node, name)
		result[name] = struct {
			Available bool
			Value     any
		}{available, value}
	}
	return result
}
