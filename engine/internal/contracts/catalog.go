package contracts

import "strings"

// DeviceManagementMethod identifies store-level device operations from the
// canonical catalog. Project, network and test APIs cannot enter this scope.
func DeviceManagementMethod(method string) bool {
	info, ok := Methods[method]
	return ok && info.Workspace == "optional" && (strings.HasPrefix(method, "device.") || method == "request.status")
}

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
