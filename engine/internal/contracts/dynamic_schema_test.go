package contracts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDynamicSchemaValidatesLocalReferencesAndRejectsWrongValues(t *testing.T) {
	schema := map[string]any{"$schema": "https://json-schema.org/draft/2020-12/schema", "$defs": map[string]any{"value": map[string]any{"type": "integer", "minimum": 2}}, "$ref": "#/$defs/value"}
	if err := ValidateJSONSchema(schema, 3); err != nil {
		t.Fatal("valid scalar with a local schema reference was rejected", err)
	}
	for _, invalid := range []any{1, "3", nil, map[string]any{}} {
		if err := ValidateJSONSchema(schema, invalid); err == nil {
			t.Fatal("caller schema did not constrain the model value", invalid)
		}
	}
}

func TestDynamicSchemaCannotLoadFilesOrCustomMetaschemas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.json")
	if err := os.WriteFile(path, []byte(`{"const":"local-file-was-read"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, schema := range []map[string]any{
		{"$ref": "file://" + path},
		{"$schema": "file://" + path},
		{"$ref": "https://example.invalid/schema"},
		{"$id": "file:///private/", "$ref": "private.json"},
	} {
		if err := ValidateJSONSchema(schema, "local-file-was-read"); err == nil {
			t.Fatal("external schema was loaded", schema)
		}
	}
}
