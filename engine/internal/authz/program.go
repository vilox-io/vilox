package authz

import (
	"slices"
	"sort"
	"strings"

	"dev.vilox/engine/internal/contracts"
)

// Program domains expose existing Engine capabilities within one workspace;
// they do not create another resource owner or an author-worker identity.
var programDomains = map[string][]string{
	"view":    {"view"},
	"device":  {"control.manual", "device.manage"},
	"network": {"network.manual"},
	"run":     {"run"},
}

func programDomain(scope string) string {
	for domain, scopes := range programDomains {
		if slices.Contains(scopes, scope) {
			return domain
		}
	}
	return ""
}

// ProgramAllowed also applies current workspace policy to program capabilities.
// Internal delegation and interactive actions are never program operations.
func ProgramAllowed(method string, info contracts.MethodInfo, scopes []string, policy map[string]any) bool {
	domain := programDomain(info.Scope)
	return domain != "" && !strings.HasPrefix(method, "auth.") && !info.Human &&
		slices.Contains(scopes, info.Scope) && policy["view"] != false && (domain == "view" || policy[domain] == true)
}

func ProgramScopes() []string {
	scopes := []string{}
	for _, capabilities := range programDomains {
		for _, scope := range capabilities {
			if !slices.Contains(scopes, scope) {
				scopes = append(scopes, scope)
			}
		}
	}
	sort.Strings(scopes)
	return scopes
}
