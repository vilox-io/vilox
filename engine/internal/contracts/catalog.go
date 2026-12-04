package contracts

func MethodParameters(name string) map[string]any {
	schema := MethodSchema(name)
	if schema == nil {
		return nil
	}
	props, _ := schema["properties"].(map[string]any)
	params, _ := props["params"].(map[string]any)
	if definitions, exists := schema["$defs"]; exists {
		params["$defs"] = definitions
	}
	return params
}
