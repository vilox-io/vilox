// Package mcpserver describes the semantic tools backed by the Engine contract.
package mcpserver

import (
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

var descriptions = map[string]string{
	"vilox_workspace":   "List projects and explicitly select one workspace for this connection. Selection cannot switch to another workspace.",
	"vilox_devices":     "Discover devices, inspect readiness and prepare device access.",
	"vilox_app":         "Manage installed Apps and reconcile an operation whose effect is unknown. Reconciliation never repeats the original operation.",
	"vilox_screen":      "Open an owned inspection session, observe its screen and marked tree, renew or close that session.",
	"vilox_act":         "Perform native actions in an owned session and reconcile unknown input effects without repeating them.",
	"vilox_assert":      "Wait for native conditions or collect matching elements in an owned inspection session.",
	"vilox_net_capture": "Open, prepare, verify, inspect and close one owned network Session; read its certificate/profile materials. Product approval uses the separate human-only CLI/Studio authorization action. Run handover and restoration belong to the Session.",
	"vilox_net_mock":    "Apply scoped network Mock rules and inspect or reset Mock state.",
	"vilox_test_run":    "Collect and maintain cases, version requirement coverage assets, map exact run checks, and inspect or cancel existing runs.",
	"vilox_trace":       "Read run reports and evidence, or open and close report export resources.",
	"vilox_explore":     "Start goal exploration and inspect or answer an outstanding goal decision.",
	"vilox_recording":   "Record an explicitly owned device session and save or close that recording. Starting a recording never implies device input.",
	"vilox_config":      "Inspect the selected workspace policy, model configuration and installed extensions.",
}

// Action preserves meaningful subdomains (case.*, verification.*, evidence.*).
// Tool membership and authorization remain exclusively in the generated method table.
func Action(tool, method string) string {
	prefix := map[string]string{"vilox_workspace": "workspace.", "vilox_devices": "device.", "vilox_app": "device.app.", "vilox_screen": "manual.", "vilox_act": "manual.", "vilox_assert": "manual.", "vilox_net_capture": "network.", "vilox_net_mock": "network.", "vilox_test_run": "run.", "vilox_trace": "report.", "vilox_explore": "explore.", "vilox_recording": "recording."}[tool]
	if tool == "vilox_act" && method == "input.reconcile" {
		return "reconcile"
	}
	if prefix != "" {
		return strings.TrimPrefix(method, prefix)
	}
	return method
}

func Resolve(tool, action string) string {
	for method, info := range contracts.Methods {
		if info.MCP == tool && Action(tool, method) == action {
			return method
		}
	}
	return ""
}

// Tools derives each action schema and annotations after per-method policy filtering.
func Tools(permits func(string, contracts.MethodInfo) bool) []any {
	groups := map[string][]string{}
	for method, info := range contracts.Methods {
		if info.MCP != "" && permits(method, info) {
			groups[info.MCP] = append(groups[info.MCP], method)
		}
	}
	if _, ok := groups["vilox_workspace"]; !ok {
		groups["vilox_workspace"] = nil
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	tools := []any{}
	for _, name := range names {
		methods := groups[name]
		sort.Slice(methods, func(i, j int) bool { return Action(name, methods[i]) < Action(name, methods[j]) })
		actions := []string{}
		variants := []any{}
		definitions := map[string]any{}
		readOnly, destructive := true, false
		if name == "vilox_workspace" {
			actions = append(actions, "select")
			variants = append(variants, map[string]any{"properties": map[string]any{"action": map[string]any{"const": "select"}, "workspaceId": map[string]any{"type": "string", "minLength": 1}, "params": map[string]any{"type": "object", "maxProperties": 0}}, "required": []string{"workspaceId"}})
			readOnly = false
		}
		for _, method := range methods {
			action, info := Action(name, method), contracts.Methods[method]
			params := contracts.MethodParameters(method)
			if defs, ok := params["$defs"].(map[string]any); ok {
				for key, value := range defs {
					definitions[key] = value
				}
				delete(params, "$defs")
			}
			actions = append(actions, action)
			variants = append(variants, map[string]any{"description": info.Description, "properties": map[string]any{"action": map[string]any{"const": action}, "params": params}, "required": []string{"params"}})
			readOnly = readOnly && !info.Mutates
			destructive = destructive || info.Destructive
		}
		tools = append(tools, map[string]any{"name": name, "description": descriptions[name], "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"action": map[string]any{"type": "string", "enum": actions}, "workspaceId": map[string]any{"type": "string", "minLength": 1}, "params": map[string]any{"type": "object"}}, "required": []string{"action"}, "additionalProperties": false, "oneOf": variants, "$defs": definitions}, "annotations": map[string]any{"readOnlyHint": readOnly, "destructiveHint": destructive}})
	}
	return tools
}
