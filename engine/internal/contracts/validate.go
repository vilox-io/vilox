package contracts

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
	"strings"
	"sync"
)

//go:embed schema.json
var schemaBytes []byte
var schemas sync.Map

func Validate(def string, value any) error {
	var schema *jsonschema.Schema
	if v, ok := schemas.Load(def); ok {
		schema = v.(*jsonschema.Schema)
	} else {
		var doc map[string]any
		if err := json.Unmarshal(schemaBytes, &doc); err != nil {
			return err
		}
		if len(def) > 7 && def[:7] == "method:" {
			methods := doc["x-methods"].(map[string]any)
			m, ok := methods[def[7:]].(map[string]any)
			if !ok {
				return fmt.Errorf("unknown method")
			}
			doc["$ref"] = nil
			delete(doc, "$ref")
			for k, v := range m["params"].(map[string]any) {
				doc[k] = v
			}
		} else if strings.HasPrefix(def, "input:") {
			operation := strings.TrimPrefix(def, "input:")
			operations, _ := doc["x-input-operations"].(map[string]any)
			if operations[operation] == nil {
				return fmt.Errorf("unknown input operation")
			}
			doc["$ref"] = "#/x-input-operations/" + operation
		} else {
			doc["$ref"] = "#/$defs/" + def
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource("https://dev.vilox.engine/validate", doc); err != nil {
			return err
		}
		s, err := c.Compile("https://dev.vilox.engine/validate")
		if err != nil {
			return err
		}
		schema = s
		schemas.Store(def, s)
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var decoded any
	if err = dec.Decode(&decoded); err != nil {
		return err
	}
	return schema.Validate(decoded)
}

func MethodSchema(name string) map[string]any {
	var document map[string]any
	if json.Unmarshal(schemaBytes, &document) != nil {
		return nil
	}
	methods, _ := document["x-methods"].(map[string]any)
	method, ok := methods[name].(map[string]any)
	if !ok {
		return nil
	}
	params, _ := method["params"].(map[string]any)
	return map[string]any{"type": "object", "properties": map[string]any{"workspaceId": map[string]any{"type": "string"}, "params": params}, "required": []string{"params"}, "additionalProperties": false, "$defs": document["$defs"]}
}
