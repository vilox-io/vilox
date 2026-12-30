// Package mcpserver describes the semantic tools backed by the Engine contract.
package mcpserver

import (
	"maps"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

var descriptions = map[string]string{
	"vilox_workspace": "Inspect and manage workspaces and their logical applications. A workspace can contain multiple applications; workspace-scoped tools require its handle or an application selector.",
	"vilox_device":    "Discover, prepare, connect, group and rename devices; inspect the screen and tree; perform native actions; read the live screen and logs.",
	"vilox_app":       "List, install, uninstall, launch and stop Apps on a device.",
	"vilox_case":      "Browse cases across accessible applications and read, save, delete, qualify or check cases; update case reference images and record device actions.",
	"vilox_run":       "List runs across accessible applications, inspect or act on a run by ID, start and rerun runs, review version trends and case assets, preview affected regression cells, diagnose input changes and failure groups, triage individual attempts, manage run storage and transfer reproduction bundles.",
	"vilox_capture":   "Start and stop capture; read flows and certificates.",
	"vilox_mock":      "List, save and delete Mock rules; select responses and scenes; create rules from captured flows.",
	"vilox_env":       "Read and set the current environment and capture host allowlist.",
	"vilox_context":   "List, search and read protocol, code and knowledge sources; publish knowledge entries.",
	"vilox_catalog":   "Browse and configure catalog sources, plan upgrades and apply packages for one workspace.",
	"vilox_plugin":    "List, install, remove, enable, select capability providers, configure and call plugins for one workspace.",
	"vilox_task":      "Plan, start and inspect test tasks.",
	"vilox_agent":     "Search and manage task-loop conversations across accessible applications by session ID; list, message, step and cancel them.",
	"vilox_model":     "Read and update model configuration for one workspace.",
	"vilox_engine":    "Read Engine status and stop the Engine.",
}

// Action is the method name without its resource prefix.
func Action(tool, method string) string {
	if tool == "vilox_workspace" && method == "lab.install" {
		return "install-lab"
	}
	prefix := strings.TrimPrefix(tool, "vilox_") + "."
	return strings.TrimPrefix(method, prefix)
}

// Both discovery and dispatch use the public contract mapping. A method
// without a tool belongs to another entry point.
var toolActions = func() map[string]map[string]string {
	index := make(map[string]map[string]string)
	for method, info := range contracts.Methods {
		if info.MCP == "" {
			continue
		}
		if index[info.MCP] == nil {
			index[info.MCP] = make(map[string]string)
		}
		index[info.MCP][Action(info.MCP, method)] = method
	}
	return index
}()

func Resolve(tool, action string) string {
	return toolActions[tool][action]
}

// Tools derives each action schema and annotations from the method contract.
func Tools() []any {
	tools := make([]any, 0, len(toolActions))
	for _, name := range slices.Sorted(maps.Keys(toolActions)) {
		actions := slices.Sorted(maps.Keys(toolActions[name]))
		properties := map[string]any{
			"action":      map[string]any{"type": "string", "enum": actions, "description": "Action to run."},
			"application": map[string]any{"type": "string", "minLength": 1, "description": "Logical app ID, name, or package ID for this call."},
			"workspaceId": map[string]any{"type": "string", "minLength": 1, "description": "Workspace ID for this call. Choose it or application when multiple workspaces are available."},
			"params":      map[string]any{"type": "object", "description": "Action-specific parameters."},
		}
		variants := make([]any, 0, len(actions))
		definitions := map[string]any{}
		readOnly, destructive := true, false
		for _, action := range actions {
			method := Resolve(name, action)
			info := contracts.Methods[method]
			params := contracts.MethodParameters(method)
			if defs, ok := params["$defs"].(map[string]any); ok {
				maps.Copy(definitions, defs)
				delete(params, "$defs")
			}
			// Hosts deriving a signature from each oneOf branch need the
			// selectors and discriminator even when they ignore the parent.
			fields := maps.Clone(properties)
			fields["action"] = map[string]any{"type": "string", "const": action}
			fields["params"] = params
			required := []string{"action"}
			if keys, _ := params["required"].([]any); len(keys) > 0 {
				required = append(required, "params")
			}
			variants = append(variants, map[string]any{
				"type": "object", "description": info.Description,
				"properties": fields, "required": required, "additionalProperties": false,
			})
			readOnly = readOnly && !info.Mutates
			destructive = destructive || info.Destructive
		}
		tools = append(tools, map[string]any{
			"name": name, "description": descriptions[name],
			"inputSchema": map[string]any{
				"type": "object", "properties": properties, "required": []string{"action"},
				"additionalProperties": false, "oneOf": variants, "$defs": definitions,
			},
			"annotations": map[string]any{"readOnlyHint": readOnly, "destructiveHint": destructive},
		})
	}
	return tools
}
