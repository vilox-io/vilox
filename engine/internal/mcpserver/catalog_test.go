package mcpserver

import (
	"dev.vilox/engine/internal/contracts"
	"strings"
	"testing"
)

func TestSemanticCatalogComesFromMethodMetadataWithoutLegacyEntrances(t *testing.T) {
	all := Tools(func(_ string, _ contracts.MethodInfo) bool { return true })
	groups := map[string]bool{}
	for _, info := range contracts.Methods {
		if info.MCP != "" {
			groups[info.MCP] = true
		}
	}
	if len(all) != len(groups) {
		t.Fatal(len(all), len(groups))
	}
	seen := map[string]bool{}
	methodActions := map[string]string{}
	for method, info := range contracts.Methods {
		if info.MCP == "" {
			continue
		}
		key := info.MCP + "/" + Action(info.MCP, method)
		if previous := methodActions[key]; previous != "" {
			t.Fatalf("ambiguous semantic action %s: %s and %s", key, previous, method)
		}
		methodActions[key] = method
	}
	for _, raw := range all {
		tool := raw.(map[string]any)
		name := tool["name"].(string)
		if tool["description"] == "" {
			t.Fatal("missing semantic tool description", name)
		}
		if seen[name] || !strings.HasPrefix(name, "vilox_") {
			t.Fatal(name)
		}
		seen[name] = true
		props := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		for _, action := range props["action"].(map[string]any)["enum"].([]string) {
			if name == "vilox_workspace" && action == "select" {
				continue
			}
			m := Resolve(name, action)
			if m == "" || contracts.Methods[m].MCP != name {
				t.Fatal(name, action, m)
			}
		}
	}
	for _, old := range []string{"vilox_run_start", "vilox_device_list", "vilox_manual_action", "vilox_workspace_select"} {
		if Resolve(old, "start") != "" || seen[old] {
			t.Fatal(old)
		}
	}
}
func TestSemanticCatalogPrunesEveryActionAndItsSchemaByPolicy(t *testing.T) {
	tools := Tools(func(m string, _ contracts.MethodInfo) bool { return m == "run.list" })
	if len(tools) != 2 {
		t.Fatal(tools)
	}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		if tool["name"] != "vilox_test_run" {
			continue
		}
		s := tool["inputSchema"].(map[string]any)
		actions := s["properties"].(map[string]any)["action"].(map[string]any)["enum"].([]string)
		if len(actions) != 1 || actions[0] != "list" || len(s["oneOf"].([]any)) != 1 {
			t.Fatal(s)
		}
		if tool["annotations"].(map[string]any)["readOnlyHint"] != true {
			t.Fatal(tool)
		}
	}
}

func TestSemanticSchemasKeepReachableDefinitionsAtToolRoot(t *testing.T) {
	for _, raw := range Tools(func(_ string, _ contracts.MethodInfo) bool { return true }) {
		tool := raw.(map[string]any)
		schema := tool["inputSchema"].(map[string]any)
		defs := schema["$defs"].(map[string]any)
		var walk func(any)
		walk = func(value any) {
			switch x := value.(type) {
			case map[string]any:
				if ref, ok := x["$ref"].(string); ok && strings.HasPrefix(ref, "#/$defs/") {
					name := strings.Split(strings.TrimPrefix(ref, "#/$defs/"), "/")[0]
					if defs[name] == nil {
						t.Fatalf("%s has unresolved schema reference %s", tool["name"], ref)
					}
				}
				for _, child := range x {
					walk(child)
				}
			case []any:
				for _, child := range x {
					walk(child)
				}
			}
		}
		walk(schema)
	}
}
