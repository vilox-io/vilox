package contracts

import "strings"

// MethodSchema returns an independently owned schema containing only reachable
// definitions. Callers can annotate the properties without changing the protocol.
func MethodSchema(name string) map[string]any {
	params := MethodParameters(name)
	if params == nil {
		return nil
	}
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"workspaceId": map[string]any{"type": "string"},
			"params":      params,
		},
		"required":             []any{"params"},
		"additionalProperties": false,
	}
	if defs, ok := params["$defs"]; ok {
		schema["$defs"] = defs
		delete(params, "$defs")
	}
	return schema
}

func MethodParameters(name string) map[string]any {
	doc, err := schemaDocument()
	if err != nil {
		panic(err)
	}
	method, ok := doc["x-methods"].(map[string]any)[name].(map[string]any)
	if !ok {
		return nil
	}
	all := doc["$defs"].(map[string]any)
	params := method["params"].(map[string]any)
	if ref, ok := params["$ref"].(string); ok {
		params = all[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
	}
	defs := map[string]any{}
	collectDefinitions(params, all, defs)
	result := copySchema(params).(map[string]any)
	if len(defs) != 0 {
		result["$defs"] = copySchema(defs)
	}
	return result
}

// The document is decoded once. Only maps and arrays need an owned copy.
func copySchema(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			out[key] = copySchema(child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = copySchema(child)
		}
		return out
	default:
		return value
	}
}

func collectDefinitions(value any, all, selected map[string]any) {
	switch value := value.(type) {
	case map[string]any:
		if ref, ok := value["$ref"].(string); ok && strings.HasPrefix(ref, "#/$defs/") {
			name, _, _ := strings.Cut(strings.TrimPrefix(ref, "#/$defs/"), "/")
			if _, exists := selected[name]; !exists {
				definition, exists := all[name]
				if !exists {
					panic("Unknown schema reference: " + ref)
				}
				selected[name] = definition
				collectDefinitions(definition, all, selected)
			}
		}
		for _, child := range value {
			collectDefinitions(child, all, selected)
		}
	case []any:
		for _, child := range value {
			collectDefinitions(child, all, selected)
		}
	}
}
