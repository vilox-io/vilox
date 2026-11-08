package contracts

import (
	"encoding/json"

	"dev.vilox/engine/internal/digest"
)

// ExplorationDefinitionHash addresses frozen exploration content, excluding only
// the preparation and nested Worker-definition creation timestamps.
func ExplorationDefinitionHash(definition any) (string, error) {
	raw, err := json.Marshal(definition)
	if err != nil {
		return "", err
	}
	var content map[string]any
	if err = DecodeJSON(raw, &content); err != nil {
		return "", err
	}
	delete(content, "preparedAt")
	if execution, ok := content["execution"].(map[string]any); ok {
		if frozen, ok := execution["definition"].(map[string]any); ok {
			delete(frozen, "createdAt")
		}
	}
	raw, err = json.Marshal(content)
	if err != nil {
		return "", err
	}
	return digest.Hash(raw), nil
}
