package agentloop

import "sort"

func (s Session) allowedMethods(capability string) []string {
	methods := make([]string, 0, len(toolWhitelist))
	for method := range toolWhitelist {
		if s.allowedTool(capability, method) {
			methods = append(methods, method)
		}
	}
	sort.Strings(methods)
	return methods
}

// Normal conversations use open tool arguments and result facts, including
// after an observation hands control to decide. Only LiveOnly is restricted
// to the closed device and Web shapes.
func (s Session) actionSchema() map[string]any {
	methods := s.allowedMethods(s.modelCapability())
	if s.LiveOnly {
		return liveActionEnvelope(s, methods)
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type": map[string]any{
				"type": "string",
				"enum": []string{ActionTool, ActionAsk, ActionDone, ActionFail, ActionWait},
			},
			"method": map[string]any{
				"type": "string",
				"enum": append([]string{""}, methods...),
			},
			"params": map[string]any{"type": "object", "additionalProperties": true},
			"text":   map[string]any{"type": "string"},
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

// A tool action and a terminal action cannot share one method enum. Strict
// mode would otherwise accept type=tool with an empty method, and the engine
// would reject it only after the provider had already spent the decision.
func liveActionEnvelope(s Session, methods []string) map[string]any {
	required := []string{"type", "method", "params", "text", "result", "reason"}
	text := map[string]any{"type": "string"}
	unusedResult := map[string]any{
		"type":                 "object",
		"properties":           map[string]any{},
		"required":             []string{},
		"additionalProperties": false,
	}
	// Done facts are open. The gateway owns their protocol-specific encoding.
	doneResult := map[string]any{"type": "object", "additionalProperties": true}
	askResult := map[string]any{"anyOf": []any{
		unusedResult,
		map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"localInputNodeRef": map[string]any{"type": "integer"}},
			"required":             []string{"localInputNodeRef"},
			"additionalProperties": false,
		},
		map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"localInputLabel": map[string]any{"type": "string"}},
			"required":             []string{"localInputLabel"},
			"additionalProperties": false,
		},
	}}
	reason := map[string]any{"type": "string"}
	blank := ""
	tool := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type":   map[string]any{"type": "string", "const": ActionTool},
			"method": map[string]any{"type": "string", "enum": methods},
			"params": liveActionParams(s.webToolsAllowed()),
			"text":   text,
			"result": unusedResult,
			"reason": reason,
		},
		"required":             required,
		"additionalProperties": false,
	}
	ask := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type":   map[string]any{"type": "string", "const": ActionAsk},
			"method": map[string]any{"type": "string", "enum": []string{blank}},
			"params": unusedResult,
			"text":   text,
			"result": askResult,
			"reason": reason,
		},
		"required":             required,
		"additionalProperties": false,
	}
	done := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type":   map[string]any{"type": "string", "const": ActionDone},
			"method": map[string]any{"type": "string", "enum": []string{blank}},
			"params": unusedResult,
			"text":   text,
			"result": doneResult,
			"reason": reason,
		},
		"required":             required,
		"additionalProperties": false,
	}
	idle := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"type":   map[string]any{"type": "string", "enum": []string{ActionFail, ActionWait}},
			"method": map[string]any{"type": "string", "enum": []string{blank}},
			"params": unusedResult,
			"text":   text,
			"result": unusedResult,
			"reason": reason,
		},
		"required":             required,
		"additionalProperties": false,
	}
	return map[string]any{"anyOf": []any{tool, ask, done, idle}}
}

// Each branch is closed and requires all of its keys. Separate shapes keep
// omitted options distinct from false, zero and empty input.
func liveActionParams(web bool) map[string]any {
	fields := map[string]string{
		"nodeRef": "integer", "targetText": "string", "durationMs": "integer",
		"direction": "string", "key": "string", "text": "string", "replace": "boolean",
		"repeatCount": "integer", "visualQuestion": "string", "tree": "boolean",
		"rootRef": "integer", "title": "string", "readback": "string",
	}
	var choices []map[string]any
	add := func(actions []string, keys ...string) {
		properties := map[string]any{}
		required := make([]string, 0, len(keys)+1)
		if len(actions) > 0 {
			properties["action"] = map[string]any{"type": "string", "enum": actions}
			required = append(required, "action")
		}
		for _, key := range keys {
			field := map[string]any{"type": fields[key]}
			switch key {
			case "direction":
				field["enum"] = []string{"up", "down", "left", "right"}
			case "readback":
				field["enum"] = []string{"native"}
			}
			properties[key] = field
			required = append(required, key)
		}
		choices = append(choices, map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false})
	}
	add(nil)
	add(nil, "tree")
	add(nil, "visualQuestion")
	add(nil, "tree", "visualQuestion")
	add([]string{"back", "home"})
	add([]string{"key"}, "key")
	add([]string{"scroll"}, "nodeRef", "direction")
	add([]string{"tap", "longPress"}, "nodeRef")
	add([]string{"tap", "longPress"}, "nodeRef", "targetText")
	add([]string{"longPress"}, "nodeRef", "durationMs")
	add([]string{"longPress"}, "nodeRef", "durationMs", "targetText")
	for _, options := range [][]string{nil, {"replace"}, {"repeatCount"}, {"replace", "repeatCount"}} {
		add([]string{"type"}, append([]string{"nodeRef", "text"}, options...)...)
	}
	if web {
		add(nil, "title")
		add(nil, "rootRef")
		add(nil, "nodeRef")
		add(nil, "nodeRef", "readback")
		add(nil, "nodeRef", "text")
	}
	return map[string]any{"anyOf": choices}
}
