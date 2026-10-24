package authority

import (
	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

// Native candidates do not grant input authority. iOS omits expensive hit-point
// clickability from its readiness sample; an expression requesting that fact
// chooses retained complete reads before the first read, never on read failure.
type nativeReadiness struct {
	complete      bool
	omitClickable bool
}

func (s *nativeScope) readiness(queries []any, attributes ...string) (nativeReadiness, error) {
	if s.device.Platform != "ios" {
		return nativeReadiness{}, nil
	}
	needsClickable := containsString(attributes, "clickable")
	for _, query := range queries {
		fields, err := uiselect.Attributes(query)
		if err != nil {
			return nativeReadiness{}, err
		}
		needsClickable = needsClickable || containsString(fields, "clickable")
	}
	return nativeReadiness{complete: needsClickable, omitClickable: !needsClickable}, nil
}

// This copy is used only for comparing readiness samples. Selectors see the
// original node (and its unavailableFields), and inputs use the full retained
// Observation. Clearing this omitted signature field does not assert false.
func (p nativeReadiness) signatureNode(node contracts.UINode) contracts.UINode {
	node.NodeID = ""
	node.Children = nil
	if p.omitClickable {
		node.Clickable = false
		unavailable := make([]string, 0, len(node.UnavailableFields))
		for _, field := range node.UnavailableFields {
			if field != "clickable" {
				unavailable = append(unavailable, field)
			}
		}
		node.UnavailableFields = unavailable
	}
	return node
}
