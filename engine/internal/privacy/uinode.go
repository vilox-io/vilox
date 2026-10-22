package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"sort"
)

// Native selector facts describe the captured UI. Redaction makes a fact
// unavailable; its replacement text must never become evidence of absence.
func (c *Context) sensitiveNode(node contracts.UINode) bool {
	if node.Sensitive || c.HasSecret(node.ID) || c.HasSecret(node.Text) {
		return true
	}
	for _, text := range []*string{node.Label, node.Placeholder, node.Hint} {
		if text != nil && c.HasSecret(*text) {
			return true
		}
	}
	for _, selector := range c.sensitive {
		if matchNode(node, selector) {
			return true
		}
	}
	return false
}

func (c *Context) redactUINode(node contracts.UINode) map[string]any {
	// Preserve the generated wire fields, including known empty strings/false.
	// Children are projected separately: serializing the entire subtree again
	// at every ancestor makes a deep hierarchy require quadratic work.
	fields := node
	fields.Children = nil
	raw, _ := json.Marshal(fields)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	unavailable := map[string]bool{}
	for _, field := range node.UnavailableFields {
		unavailable[field] = true
	}
	sensitive := c.sensitiveNode(node)
	out["sensitive"] = sensitive
	for _, field := range []string{"id", "text", "class", "package", "label", "placeholder", "hint", "role"} {
		text, exists := out[field].(string)
		if !exists {
			continue
		}
		value := c.redactString(text)
		masked := sensitive && (field == "text" || field == "label" || field == "placeholder" || field == "hint")
		if masked {
			value = "[masked]"
		}
		if value != text || masked {
			unavailable[field] = true
		}
		out[field] = value
	}
	if len(node.Children) != 0 {
		out["children"] = c.RedactValue(node.Children)
	}
	if len(unavailable) != 0 {
		fields := make([]string, 0, len(unavailable))
		for field := range unavailable {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		out["unavailableFields"] = fields
	}
	return out
}
