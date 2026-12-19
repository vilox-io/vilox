package agentloop

import "sort"

// ActionSchema describes the complete JSON envelope accepted by
// agentloop.Action. Every field is required so strict structured output does
// not drop method or params; non-tool actions represent unused fields with
// empty strings and empty objects. Tool actions must still carry a non-empty
// whitelisted method, which the Engine enforces on receipt.
// The openai-responses strict wire cannot represent open objects, so the
// model gateway encodes the dynamic params and result fields as JSON object
// text on the wire only and decodes them back before returning. Keep this
// envelope flat: dynamic objects nested deeper would not be decoded.
func ActionSchema() map[string]any {
	methods := []string{""}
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
		"required":             []string{"type", "method", "params", "text", "result", "reason"},
		"additionalProperties": false,
	}
}
