package extensions

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

type applicationDeclaration struct {
	ID      string                     `json:"id"`
	Name    string                     `json:"name"`
	Targets map[string]json.RawMessage `json:"targets"`
}

// Read application data from the same immutable checkout as the cases.
// A repository can suggest launch IDs but cannot grant device permissions.
func readApplication(root *os.Root, id string) (string, map[string]string, error) {
	body, err := root.ReadFile(filepath.Join("apps", id, "app.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	var app applicationDeclaration
	if contracts.DecodeJSON(body, &app) != nil || app.ID != id || !casepkg.ValidApplicationID(id) || strings.TrimSpace(app.Name) == "" || len(app.Targets) == 0 {
		return "", nil, errors.New("APPLICATION_DECLARATION_INVALID")
	}
	targets := map[string]string{}
	for platform, raw := range app.Targets {
		switch platform {
		case "android", "ios", "harmony":
		default:
			return "", nil, fmt.Errorf("APPLICATION_PLATFORM_INVALID: %s", platform)
		}
		var packageID string
		if json.Unmarshal(raw, &packageID) == nil && providers.ValidAppID(packageID) {
			targets[platform] = packageID
			continue
		}
		var variants map[string]string
		if json.Unmarshal(raw, &variants) != nil || len(variants) == 0 {
			return "", nil, fmt.Errorf("APPLICATION_TARGET_INVALID: %s", platform)
		}
		for kind, target := range variants {
			if (kind != "physical" && kind != "simulator") || !providers.ValidAppID(target) {
				return "", nil, fmt.Errorf("APPLICATION_TARGET_INVALID: %s/%s", platform, kind)
			}
			targets[platform+":"+kind] = target
		}
	}
	return app.Name, targets, nil
}

func (entry CatalogEntry) MatchesApplication(workspace contracts.Workspace) bool {
	if _, found := contracts.ApplicationTargets(workspace.Applications, workspace.AppID, workspace.Apps, entry.CaseAppID); found {
		return true
	}
	return entry.matchesPrimaryApp(workspace.AppID, workspace.Apps)
}

// matchesPrimaryApp decides catalog visibility for a workspace that declares
// no logical application ID. The repository-declared package mapping may
// suggest the binding, but a raw package name is never treated as the
// application ID itself.
func (entry CatalogEntry) matchesPrimaryApp(appID string, packages map[string]string) bool {
	if entry.Kind != "case" {
		return true
	}
	if appID != "" {
		return appID == entry.CaseAppID
	}
	matched := false
	for key, target := range entry.CaseTargets {
		local := packages[key]
		if local == "" {
			continue
		}
		if local != target {
			return false
		}
		matched = true
	}
	return matched
}
