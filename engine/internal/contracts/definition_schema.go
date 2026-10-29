package contracts

import (
	"encoding/json"
	"sync"
)

var definitionSchemas sync.Map

// DefinitionSchema gives model authors the same output contract used by
// Validate, including reachable definitions rather than a second handwritten
// description of NetworkRule and its stateful response shapes.
func DefinitionSchema(name string) json.RawMessage {
	if encoded, ok := definitionSchemas.Load(name); ok {
		return append(json.RawMessage(nil), encoded.([]byte)...)
	}
	var catalog map[string]any
	if err := json.Unmarshal(schemaBytes, &catalog); err != nil {
		panic(err)
	}
	all := catalog["$defs"].(map[string]any)
	if _, exists := all[name]; !exists {
		return nil
	}
	schema := map[string]any{"$ref": "#/$defs/" + name}
	selected := map[string]any{}
	collectDefinitions(schema, all, selected)
	schema["$defs"] = selected
	encoded, err := json.Marshal(schema)
	if err != nil {
		panic(err)
	}
	definitionSchemas.Store(name, encoded)
	return append(json.RawMessage(nil), encoded...)
}
