package orchestrator

import (
	"fmt"
	"maps"
	"sort"

	"dev.vilox/engine/internal/contracts"
)

// An action is a complete authored command, not a target whose direction or
// input value will be chosen in a later model call. This also lets progress
// exclude an exact state/action edge before presenting the next decision.
func goalActions(candidates []goalCandidate, request contracts.GoalRequest) []goalCandidate {
	refs := make([]string, 0, len(request.Inputs))
	for ref := range request.Inputs {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	result := []goalCandidate{}
	for _, candidate := range candidates {
		params := map[string]any{}
		if candidate.Key != "" {
			params["key"] = candidate.Key
		}
		if candidate.Selector != nil {
			params["selector"] = candidate.Selector
		}
		if candidate.WebContext != "" {
			params["selector"], params["contextId"] = candidate.WebSelector, candidate.WebContext
			params["web"] = contracts.GoalWebScope{URL: request.Web.URL, RootPath: request.Web.RootPath, DebugPort: request.Web.DebugPort}
		}
		appendAction := func(description string, values map[string]any) {
			action := candidate
			action.ID, action.Description, action.Params = fmt.Sprintf("c%d", len(result)), description, values
			result = append(result, action)
		}
		switch candidate.Operation {
		case "type", "web.fill":
			for _, ref := range refs {
				input := request.Inputs[ref]
				if candidate.Operation == "web.fill" && !input.Replace {
					continue
				}
				values := maps.Clone(params)
				values["inputRef"], values["text"], values["replace"] = ref, input.Text, input.Replace
				appendAction(fmt.Sprintf("%s; supplied input %q: text=%q replace=%t", candidate.Description, ref, input.Text, input.Replace), values)
			}
		case "scroll":
			for _, direction := range []struct{ value, effect string }{
				{"up", "swipe upward to reveal content below"}, {"down", "swipe downward to reveal content above"},
				{"left", "swipe leftward to reveal content to the right"}, {"right", "swipe rightward to reveal content to the left"},
			} {
				values := maps.Clone(params)
				values["direction"] = direction.value
				appendAction(fmt.Sprintf("%s; direction=%s (%s)", candidate.Description, direction.value, direction.effect), values)
			}
		default:
			appendAction(candidate.Description, params)
		}
	}
	return result
}
