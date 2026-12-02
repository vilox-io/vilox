package authz

import (
	"slices"
	"sort"

	"dev.vilox/engine/internal/contracts"
)

// MCPAllowed is shared by discovery and RPC admission. The catalog declares
// the domain policy; neither transport maintains its own operation whitelist.
func MCPAllowed(info contracts.MethodInfo, scopes []string, policy map[string]any) bool {
	if info.MCP == "" || info.MCPPolicy == "" || policy["view"] == false || !slices.Contains(scopes, info.Scope) {
		return false
	}
	if info.MCPPolicy == "view" {
		return !info.Human
	}
	return policy[info.MCPPolicy] == true && (!info.Human || info.MCPPolicy == "freeze")
}

func MCPScopes(policy map[string]any) []string {
	scopes := []string{"view"}
	for _, info := range contracts.Methods {
		if MCPAllowed(info, []string{info.Scope}, policy) && !slices.Contains(scopes, info.Scope) {
			scopes = append(scopes, info.Scope)
		}
	}
	sort.Strings(scopes)
	return scopes
}
