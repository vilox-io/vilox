package orchestrator

import (
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

func systemDialogPackage(platform, pkg string) bool {
	return slices.Contains(providers.SystemDialogApps(platform), pkg)
}

func systemDialogsAccepted(workspace contracts.Workspace) bool {
	value, ok := workspace.Policy["systemDialogs"].(string)
	return !ok || value != "manual"
}

func systemDialogApp(platform string, observation contracts.Observation) string {
	if systemDialogPackage(platform, observation.AppContext) {
		return observation.AppContext
	}
	present := map[string]bool{}
	var visit func([]contracts.UINode)
	visit = func(nodes []contracts.UINode) {
		for _, node := range nodes {
			if systemDialogPackage(platform, node.Package) && (node.Visible == nil || *node.Visible) {
				present[node.Package] = true
			}
			visit(node.Children)
		}
	}
	visit(observation.Tree)
	if len(present) == 1 {
		for pkg := range present {
			return pkg
		}
	}
	return ""
}

// A wait/read for the system window itself must not be mistaken for the
// interruption that the dialog causes for the business target.
func selectorUsesDialogPackage(selector any, pkg string) bool {
	switch value := selector.(type) {
	case map[string]any:
		for key, item := range value {
			if key == "package" {
				if name, ok := item.(string); ok && name == pkg {
					return true
				}
			}
			if selectorUsesDialogPackage(item, pkg) {
				return true
			}
		}
	case []any:
		for _, item := range value {
			if selectorUsesDialogPackage(item, pkg) {
				return true
			}
		}
	}
	return false
}
