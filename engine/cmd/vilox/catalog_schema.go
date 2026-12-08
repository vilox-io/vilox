package main

import (
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

func commandParameterSchema(method string) map[string]any {
	root := contracts.MethodParameters(method)
	return resolveCLIParameter(root, root)
}

// Resolve references for flag names, value parsing and help only. Parameter
// validation still uses the complete authoritative schema in contracts.Validate.
func resolveCLIParameter(schema, root map[string]any) map[string]any {
	resolved := map[string]any{}
	seen := map[string]bool{}
	for {
		for key, value := range schema {
			if _, exists := resolved[key]; !exists && key != "$ref" {
				resolved[key] = value
			}
		}
		ref, ok := schema["$ref"].(string)
		if !ok {
			return resolved
		}
		if !strings.HasPrefix(ref, "#/") || seen[ref] {
			panic("Invalid CLI schema reference: " + ref)
		}
		seen[ref] = true
		var target any = root
		for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			key := strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
			target = target.(map[string]any)[key]
		}
		var found bool
		schema, found = target.(map[string]any)
		if !found {
			panic("Unknown CLI schema reference: " + ref)
		}
	}
}
