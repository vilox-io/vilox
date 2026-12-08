package selector

import "github.com/vilox-io/vilox/engine/contracts"

// Attribute reads one captured fact. Unavailable facts are distinct from
// known empty strings and false values, for both matching and property reads.
func Attribute(node contracts.UINode, name string) (any, bool) {
	for _, unavailable := range node.UnavailableFields {
		if unavailable == name {
			return nil, false
		}
	}
	var text *string
	var boolean *bool
	switch name {
	case "nodeId":
		return node.NodeID, true
	case "id":
		return node.ID, true
	case "class":
		return node.Class, true
	case "typeName":
		return node.TypeName, node.TypeName != ""
	case "package":
		return node.Package, true
	case "text":
		return node.Text, true
	case "bounds":
		return node.Bounds, len(node.Bounds) == 4
	case "inputProtection":
		return node.InputProtection, node.InputProtection != ""
	case "label":
		text = node.Label
	case "placeholder":
		text = node.Placeholder
	case "hint":
		text = node.Hint
	case "role":
		text = node.Role
	case "enabled":
		return node.Enabled, true
	case "clickable":
		return node.Clickable, true
	case "visible":
		boolean = node.Visible
	case "focused":
		boolean = node.Focused
	case "checked":
		boolean = node.Checked
	case "scrollable":
		boolean = node.Scrollable
	case "selected":
		boolean = node.Selected
	case "editable":
		boolean = node.Editable
	}
	if text != nil {
		return *text, true
	}
	if boolean != nil {
		return *boolean, true
	}
	return nil, false
}
