// Package mcpserver describes the semantic tools backed by the Engine contract.
package mcpserver

import (
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

var descriptions = map[string]string{
	"vilox_workspace": "Create, inspect, transfer or remove managed workspaces and external project registrations.",
	"vilox_device":    "Discover, prepare, connect, group and rename devices; inspect the screen and tree; perform native actions; read the live screen and logs.",
	"vilox_app":       "List, install, uninstall, launch and stop Apps on a device.",
	"vilox_case":      "List, read, save, delete and check cases; qualify them; save baselines; record device actions.",
	"vilox_run":       "Start, inspect, cancel and rerun runs. Triage failures, manage run storage and favorites, and transfer reproduction bundles.",
	"vilox_capture":   "Start and stop capture; read flows and certificates.",
	"vilox_mock":      "List, save and delete Mock rules; select responses and scenes; create rules from captured flows.",
	"vilox_env":       "Read and set the current environment and capture host allowlist.",
	"vilox_context":   "List, search and read protocol, code and knowledge sources; publish knowledge entries.",
	"vilox_plugin":    "List, install, remove, enable, configure and call plugins.",
	"vilox_task":      "Plan, start and inspect test tasks.",
	"vilox_agent":     "Create and drive task-loop agent sessions for mobile testing and device operation; message, step, approve and cancel them.",
	"vilox_model":     "Read and update model settings.",
	"vilox_engine":    "Read Engine status and stop the Engine.",
}

// Action is the method name without its resource prefix.
func Action(tool, method string) string {
	prefix := strings.TrimPrefix(tool, "vilox_") + "."
	return strings.TrimPrefix(method, prefix)
}

func Resolve(tool, action string) string {
	for method, info := range contracts.Methods {
		if info.MCP == tool && Action(tool, method) == action {
			return method
		}
	}
	return ""
}

// Tools derives each action schema and annotations from the method contract.
func Tools() []any {
	groups := map[string][]string{}
	for method, info := range contracts.Methods {
		if info.MCP != "" {
			groups[info.MCP] = append(groups[info.MCP], method)
		}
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
		tools = append(tools, map[string]any{"name": name, "description": descriptions[name], "inputSchema": map[string]any{"type": "object", "properties": map[string]any{
			"action":      map[string]any{"type": "string", "enum": actions, "description": "Action to run, named after the resource method."},
			"workspaceId": map[string]any{"type": "string", "minLength": 1, "description": "Workspace ID; reused by later calls until changed."},
			"params":      map[string]any{"type": "object", "description": "Action-specific parameters; see the matching action variant."},
		}, "required": []string{"action"}, "additionalProperties": false, "oneOf": variants, "$defs": definitions}, "annotations": map[string]any{"readOnlyHint": readOnly, "destructiveHint": destructive}})
	}
	return tools
}
