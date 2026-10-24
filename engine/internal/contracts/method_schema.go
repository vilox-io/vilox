package contracts

import (
	"encoding/json"
	"strings"
	"sync"
)

var methodCatalog struct {
	sync.Once
	documents map[string][]byte
}

// MethodSchema returns an independently owned schema containing only reachable
// definitions. Discovery must not copy the whole native/author protocol into
// every tool, and callers may add CLI metadata without mutating the catalog.
func MethodSchema(name string) map[string]any {
	methodCatalog.Do(func() {
		var document map[string]any
		if err := json.Unmarshal(schemaBytes, &document); err != nil {
			panic(err) // The embedded authoritative schema is a build input.
		}
		methods := document["x-methods"].(map[string]any)
		definitions := document["$defs"].(map[string]any)
		methodCatalog.documents = make(map[string][]byte, len(methods))
		for name, value := range methods {
			params := value.(map[string]any)["params"]
			defs := map[string]any{}
			collectMethodDefinitions(params, definitions, defs)
			schema := map[string]any{"type": "object", "properties": map[string]any{"workspaceId": map[string]any{"type": "string"}, "params": params}, "required": []string{"params"}, "additionalProperties": false}
			if len(defs) != 0 {
				schema["$defs"] = defs
			}
			encoded, err := json.Marshal(schema)
			if err != nil {
				panic(err)
			}
			methodCatalog.documents[name] = encoded
		}
	})
	encoded, exists := methodCatalog.documents[name]
	if !exists {
		return nil
	}
	var schema map[string]any
	if err := json.Unmarshal(encoded, &schema); err != nil {
		panic(err)
	}
	return schema
}

func collectMethodDefinitions(value any, all, selected map[string]any) {
	switch value := value.(type) {
	case map[string]any:
		if ref, ok := value["$ref"].(string); ok && strings.HasPrefix(ref, "#/$defs/") {
			name, _, _ := strings.Cut(strings.TrimPrefix(ref, "#/$defs/"), "/")
			if _, exists := selected[name]; !exists {
				definition, exists := all[name]
				if !exists {
					panic("Unknown method schema reference: " + ref)
				}
				selected[name] = definition
				collectMethodDefinitions(definition, all, selected)
			}
		}
		for _, child := range value {
			collectMethodDefinitions(child, all, selected)
		}
	case []any:
		for _, child := range value {
			collectMethodDefinitions(child, all, selected)
		}
	}
}
