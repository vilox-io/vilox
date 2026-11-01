package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

// Screen retains the observation origin, screenshot/tree evidence references and
// input state used by subsequent actions while presenting a compact marked tree.
func Screen(raw json.RawMessage) (json.RawMessage, error) {
	var observation contracts.Observation
	if json.Unmarshal(raw, &observation) != nil || observation.ObsID == "" {
		return nil, errors.New("OBSERVATION_RESPONSE_INVALID")
	}
	var result map[string]any
	if json.Unmarshal(raw, &result) != nil {
		return nil, errors.New("OBSERVATION_RESPONSE_INVALID")
	}
	delete(result, "tree")
	delete(result, "treeStructure")
	var tree strings.Builder
	count, total := 0, 0
	var walk func([]contracts.UINode, int)
	walk = func(nodes []contracts.UINode, depth int) {
		for _, n := range nodes {
			total++
			if count < 200 {
				role := ""
				if n.Role != nil {
					role = *n.Role
				}
				label := n.Text
				if label == "" && n.Label != nil {
					label = *n.Label
				}
				text, _ := json.Marshal(label)
				fmt.Fprintf(&tree, "%s[%s] %s %s", strings.Repeat("  ", depth), n.NodeID, role, text)
				if n.ID != "" {
					id, _ := json.Marshal(n.ID)
					fmt.Fprintf(&tree, " id=%s", id)
				}
				if !n.Enabled {
					tree.WriteString(" disabled")
				}
				if n.Clickable {
					tree.WriteString(" clickable")
				}
				if n.Editable != nil && *n.Editable {
					tree.WriteString(" editable")
				}
				if n.Visible != nil && !*n.Visible {
					tree.WriteString(" hidden")
				}
				fmt.Fprintf(&tree, " bounds=%v\n", n.Bounds)
				count++
			}
			walk(n.Children, depth+1)
		}
	}
	walk(observation.Tree, 0)
	result["markedTree"] = tree.String()
	result["nodeCount"] = total
	result["treeTruncated"] = total > count
	return json.Marshal(result)
}
