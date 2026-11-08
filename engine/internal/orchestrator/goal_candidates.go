package orchestrator

import (
	"fmt"
	"strings"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	uiselect "dev.vilox/engine/internal/selector"
)

type goalCandidate struct {
	ID          string
	Operation   string
	Description string
	Selector    map[string]any
	Portable    bool
	Key         string
	WebContext  string
	WebSelector contracts.WebSelector
	Params      map[string]any
	edge        goalEdge
}

func goalHasNativeTargets(candidates []goalCandidate) bool {
	for _, candidate := range candidates {
		if candidate.Selector != nil {
			return true
		}
	}
	return false
}

func goalShownBounds(viewport []int64, node contracts.UINode) ([]int64, bool) {
	if !authority.Visible(node) {
		return nil, false
	}
	// AX ancestry does not establish a clipping region. Native visibility and
	// screen bounds describe ordinary targets; scroll gestures separately need
	// the reachable region shared by their entire path.
	box := uiselect.Intersect(viewport, node.Bounds)
	return box, uiselect.ValidBounds(box)
}

func nodeQueries(node contracts.UINode) []map[string]any {
	queries := []map[string]any{}
	if node.ID != "" {
		queries = append(queries, map[string]any{"id": node.ID})
	}
	for _, field := range []struct {
		name  string
		value *string
	}{{"label", node.Label}, {"placeholder", node.Placeholder}} {
		if field.value != nil && *field.value != "" {
			query := map[string]any{field.name: *field.value}
			if node.Role != nil && *node.Role != "" {
				query["role"] = *node.Role
			}
			queries = append(queries, query)
		}
	}
	if node.Text != "" {
		query := map[string]any{"text": node.Text}
		if node.Role != nil && *node.Role != "" {
			query["role"] = *node.Role
		}
		queries = append(queries, query)
	}
	return queries
}

func goalSelector(observation contracts.Observation, node contracts.UINode, ancestors []contracts.UINode, uniqueIDs map[string]int, completeIDs bool) (map[string]any, bool) {
	if completeIDs && node.ID != "" && uniqueIDs[node.ID] == 1 {
		return map[string]any{"id": node.ID}, true
	}
	unique := func(query map[string]any) bool {
		matches, err := uiselect.CompleteResolve(observation, query)
		return err == nil && len(matches) == 1 && matches[0].NodeID == node.NodeID
	}
	queries := nodeQueries(node)
	for _, query := range queries {
		if unique(query) {
			return query, true
		}
	}
	for index := len(ancestors) - 1; index >= 0; index-- {
		for _, ancestor := range nodeQueries(ancestors[index]) {
			for _, query := range queries {
				scoped := map[string]any{"kind": "descendant", "ancestor": ancestor, "locator": query}
				if unique(scoped) {
					return scoped, true
				}
			}
		}
	}
	// Live operation may use a current capture-local target. This is explicitly
	// not a portable regression selector and must remain model-dependent.
	return map[string]any{"nodeId": node.NodeID}, false
}

func goalCandidates(observation contracts.Observation, request contracts.GoalRequest, keys []string) ([]goalCandidate, error) {
	result := []goalCandidate{}
	appendCandidate := func(operation, description string, selector map[string]any, portable bool) {
		result = append(result, goalCandidate{ID: fmt.Sprintf("c%d", len(result)), Operation: operation, Description: description, Selector: selector, Portable: portable})
	}
	if request.Web.URL == "" && contracts.ObservationHasTree(observation.Projection) {
		layout, err := uiselect.Layout(observation)
		if err != nil {
			return nil, err
		}
		ids := map[string]int{}
		completeIDs := observation.TreeComplete != nil && *observation.TreeComplete
		var index func([]contracts.UINode)
		index = func(nodes []contracts.UINode) {
			for _, node := range nodes {
				if node.ID != "" {
					ids[node.ID]++
				}
				if contains(node.UnavailableFields, "id") {
					completeIDs = false
				}
				index(node.Children)
			}
		}
		index(observation.Tree)
		var visit func([]contracts.UINode, []contracts.UINode)
		visit = func(nodes []contracts.UINode, ancestors []contracts.UINode) {
			for _, node := range nodes {
				_, shown := goalShownBounds(layout.Viewport, node)
				if shown && node.Enabled {
					operations := []string{}
					if node.Clickable && !contains(node.UnavailableFields, "clickable") {
						operations = append(operations, "tap")
					}
					if node.Editable != nil && *node.Editable && !contains(node.UnavailableFields, "editable") && len(request.Inputs) > 0 {
						operations = append(operations, "type")
					}
					if node.Scrollable != nil && *node.Scrollable && !contains(node.UnavailableFields, "scrollable") {
						operations = append(operations, "scroll")
					}
					if len(operations) > 0 {
						query, portable := goalSelector(observation, node, ancestors, ids, completeIDs)
						label := ""
						if node.Label != nil {
							label = *node.Label
						}
						if label == "" && node.Text == "" {
							for _, child := range node.Children {
								if child.Text != "" {
									label += child.Text + " "
								}
							}
						}
						label = strings.TrimSpace(label)
						excerpt := func(value string) string {
							if len([]rune(value)) > 240 {
								return string([]rune(value)[:240]) + " [text excerpt]"
							}
							return value
						}
						for _, operation := range operations {
							if operation == "scroll" {
								if _, reachable := layout.Clip(node); !portable || !reachable {
									continue
								}
							}
							appendCandidate(operation, fmt.Sprintf("%s id=%q text=%q label=%q", operation, node.ID, excerpt(node.Text), excerpt(label)), query, portable)
						}
					}
				}
				visit(node.Children, append(append([]contracts.UINode(nil), ancestors...), node))
			}
		}
		visit(observation.Tree, nil)
	}
	for _, key := range keys {
		switch key {
		case "Back", "Backspace", "Enter", "Escape":
			description := "Press the declared " + key + " key"
			if key == "Back" {
				description = "Press the system Back key. It can dismiss a keyboard/dialog or return to a previous screen; on an App root it can leave the App. Its destination is not known from key support. This is not a scrolling command and key support alone does not establish that it restores a previous scroll position. Respect the task's navigation constraints; prefer an observed in-App back/close control when appropriate."
			}
			appendCandidate("key", description, nil, true)
			result[len(result)-1].Key = key
		}
	}
	if len(request.Until) > 0 {
		appendCandidate("wait", "Wait without input for an already started change to satisfy the completion condition. This cannot open a page or perform an action that has not started.", nil, true)
	}
	if request.AllowVision {
		appendCandidate("vision", "Locate the goal's visible target in an actual screenshot", nil, false)
	}
	// Explicit conditions are evaluated by the runner before choosing an action.
	// Only open-ended exploration delegates its stopping point to the model.
	if len(request.Until) == 0 && len(request.Web.Until) == 0 {
		appendCandidate("finish", "Finish goal exploration; this cannot certify a test passed", nil, true)
	}
	appendCandidate("none", "No applicable target or action; stop without guessing", nil, true)
	return result, nil
}
