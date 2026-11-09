package authority

import (
	"sort"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
)

// This plan records selector dependencies and the facts an action compares.
// Pure property reads can omit iOS hit points unless explicitly requested.
// A transient sample may establish target stability, but only the final
// complete capture can be retained or authorize input.
type nativeReadiness struct {
	complete      bool
	omitClickable bool
	readFields    []string
	fields        []string
	snapshot      bool
	capture       providers.CaptureOptions
}

// A readiness probe compares the original selector and physical target facts.
// Only the later retained capture supplies input authority. Snapshot-bound
// selectors compare every field and therefore keep the complete field set.
func (p nativeReadiness) candidateCapture() providers.CaptureOptions {
	options := p.capture
	if !p.snapshot {
		options.Fields = append([]string(nil), p.fields...)
		if options.Keyboard {
			options.Fields = append(options.Fields, "keyboardVisible")
		}
	}
	return options
}

func (s *nativeScope) readiness(queries []any, attributes ...string) (nativeReadiness, error) {
	snapshot := false
	fields := map[string]bool{"id": true, "class": true, "package": true, "bounds": true,
		"enabled": true, "visible": true, "clickable": true, "editable": true, "inputProtection": true}
	needsClickable := containsString(attributes, "clickable")
	readFields := map[string]bool{"id": true, "class": true, "bounds": true, "enabled": true}
	for _, query := range queries {
		dependencies, err := uiselect.Attributes(query)
		if err != nil {
			return nativeReadiness{}, err
		}
		needsClickable = needsClickable || containsString(dependencies, "clickable")
		for _, field := range dependencies {
			readFields[field] = true
		}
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
		if name != "count" {
			readFields[name] = true
		}
	}
	policy := nativeReadiness{snapshot: snapshot, complete: s.device.Platform == "ios" && needsClickable, omitClickable: s.device.Platform == "ios" && !needsClickable,
		capture: providers.CaptureOptions{Selectors: append([]contracts.Selector{}, queries...)}}
	// A complete structural observation does not implicitly compute every
	// node's activation point. Retained waits/collects must request this fact
	// when their actual selector or property consumes it.
	if policy.complete {
		policy.capture.Fields = []string{"clickable"}
	}
	for name := range fields {
		policy.fields = append(policy.fields, name)
	}
	for field := range readFields {
		policy.readFields = append(policy.readFields, field)
	}
	sort.Strings(policy.readFields)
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
