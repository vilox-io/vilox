package contracts

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"strings"
	"sync"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// ValidateJSONSchema validates a model-produced value against a caller-owned
// JSON schema. Resources belong to this call; no URL or file loader is permitted.
func ValidateJSONSchema(document map[string]any, value any) error {
	if document == nil {
		return fmt.Errorf("empty json schema")
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.UseLoader(closedSchemaLoader{})
	raw, err := json.Marshal(document)
	if err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return errors.New("JSON_SCHEMA_BUDGET_EXCEEDED")
	}
	var normalized any
	if err = DecodeJSON(raw, &normalized); err != nil {
		return err
	}
	if err = compiler.AddResource("https://dev.vilox.engine/agent-schema.json", normalized); err != nil {
		return err
	}
	schema, err := compiler.Compile("https://dev.vilox.engine/agent-schema.json")
	if err != nil {
		return err
	}
	return validateValue(schema, value)
}

func validateValue(schema *jsonschema.Schema, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var decoded any
	if err := DecodeJSON(encoded, &decoded); err != nil {
		return err
	}
	return schema.Validate(decoded)
}

type closedSchemaLoader struct{}

func (closedSchemaLoader) Load(string) (any, error) {
	return nil, errors.New("EXTERNAL_SCHEMA_RESOURCE_FORBIDDEN")
}

//go:embed schema.json
var schemaBytes []byte

var schemaDocument = sync.OnceValues(func() (map[string]any, error) {
	var doc map[string]any
	err := json.Unmarshal(schemaBytes, &doc)
	return doc, err
})

var schemas sync.Map

// All references in the protocol point into $defs. Compiling the entire
// protocol for one request also validates hundreds of unrelated definitions.
func compileSchema(def string) (*jsonschema.Schema, error) {
	root, err := schemaDocument()
	if err != nil {
		return nil, err
	}
	doc := maps.Clone(root)
	definitions := root["$defs"].(map[string]any)
	linked := map[string]any{}
	var entry any
	switch {
	case len(def) > len("method:") && strings.HasPrefix(def, "method:"):
		method, ok := root["x-methods"].(map[string]any)[def[len("method:"):]].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unknown method")
		}
		params := method["params"].(map[string]any)
		maps.Copy(doc, params)
		entry = params
	case strings.HasPrefix(def, "input:"), strings.HasPrefix(def, "device:"):
		kind, op, _ := strings.Cut(def, ":")
		section := "x-" + kind + "-operations"
		operations, _ := root[section].(map[string]any)
		entry = operations[op]
		if entry == nil {
			return nil, fmt.Errorf("unknown %s operation", kind)
		}
		doc["$ref"] = "#/" + section + "/" + op
	default:
		doc["$ref"] = "#/$defs/" + def
		if entry = definitions[def]; entry != nil {
			linked[def] = entry
		} else {
			// Let the compiler resolve nested or escaped JSON pointers.
			linked = definitions
		}
	}
	collectDefinitions(entry, definitions, linked)
	doc["$defs"] = linked
	c := jsonschema.NewCompiler()
	const url = "https://dev.vilox.engine/validate"
	if err := c.AddResource(url, doc); err != nil {
		return nil, err
	}
	return c.Compile(url)
}

func Validate(def string, value any) error {
	cached, ok := schemas.Load(def)
	if !ok {
		schema, err := compileSchema(def)
		if err != nil {
			return err
		}
		cached, _ = schemas.LoadOrStore(def, schema)
	}
	err := validateValue(cached.(*jsonschema.Schema), value)
	if violation, ok := err.(*jsonschema.ValidationError); ok {
		detachExpectations(violation)
	}
	return err
}

// The validator's error tree borrows enum values and numeric limits from
// the cached schema. Callers can edit a diagnostic after Validate returns.
func detachExpectations(violation *jsonschema.ValidationError) {
	switch detail := violation.ErrorKind.(type) {
	case *kind.Enum:
		detail.Want = copySchema(detail.Want).([]any)
	case *kind.Const:
		detail.Want = copySchema(detail.Want)
	case *kind.Minimum:
		detail.Want = new(big.Rat).Set(detail.Want)
	case *kind.Maximum:
		detail.Want = new(big.Rat).Set(detail.Want)
	case *kind.ExclusiveMinimum:
		detail.Want = new(big.Rat).Set(detail.Want)
	case *kind.ExclusiveMaximum:
		detail.Want = new(big.Rat).Set(detail.Want)
	case *kind.MultipleOf:
		detail.Want = new(big.Rat).Set(detail.Want)
	}
	for _, cause := range violation.Causes {
		detachExpectations(cause)
	}
}
