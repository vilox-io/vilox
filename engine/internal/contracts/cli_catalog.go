package contracts

import "strings"

// CommandNamespaces covers RPC and local CLI commands. Extensions cannot replace
// a built-in command merely because that command does not call the Engine.
func CommandNamespaces() []string {
	result := []string{"help", "version", "engine", "web", "mcp", "exec", "plugin", "service", "update", "test", "doctor", "init"}
	for _, method := range Methods {
		if root, _, _ := strings.Cut(method.CLI, " "); root != "" {
			result = append(result, root)
		}
	}
	return result
}
