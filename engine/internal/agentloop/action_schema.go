package agentloop

import "sort"

// ActionSchema describes the JSON envelope accepted by agentloop.Action.
// params and result stay open because Action decodes them as dynamic objects;
// the envelope itself only accepts the fields declared on Action.
func ActionSchema() map[string]any {
	methods := make([]string, 0, len(toolWhitelist))
	for method := range toolWhitelist {
		methods = append(methods, method)
	}
	sort.Strings(methods)
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type": map[string]any{
				"type": "string",
				"enum": []string{ActionTool, ActionAsk, ActionDone, ActionFail, ActionWait},
			},
			"method": map[string]any{
				"type": "string",
				"enum": methods,
			},
			"params": map[string]any{
				"type":                 "object",
				"additionalProperties": true,
			},
			"text": map[string]any{"type": "string"},
			"result": map[string]any{
				"type":                 "object",
				"additionalProperties": true,
			},
			"reason": map[string]any{"type": "string"},
		},
		"required":             []string{"type"},
		"additionalProperties": false,
	}
}
