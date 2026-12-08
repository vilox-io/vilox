package orchestrator

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

func definitionProject(def workersup.Definition) (*contracts.AuthorProject, error) {
	value, exists := def.Config["selectedProject"]
	if !exists {
		return nil, nil
	}
	if err := contracts.Validate("AuthorProject", value); err != nil {
		return nil, errors.New("INVALID_PROJECT_CONFIG")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var project contracts.AuthorProject
	if err = json.Unmarshal(raw, &project); err != nil {
		return nil, err
	}
	return &project, nil
}

// The author selects a project, but cannot enlarge the workspace's App scope.
// The worker binds the selected project into the definition snapshot; the
// engine only verifies the app stays inside the workspace's declared scope.
func validateProjectScope(def workersup.Definition, snapshot WorkspaceSnapshot) error {
	project, err := definitionProject(def)
	if err != nil {
		return err
	}
	if project == nil {
		return nil
	}
	if app, _ := project.Use["app"].(string); app != "" {
		authorized := slices.Contains(snapshot.AllowedApps[project.Platform], app)
		for key, value := range snapshot.Apps {
			if value == app && (key == project.Platform || key == project.Platform+":physical" || key == project.Platform+":simulator") {
				authorized = true
				break
			}
		}
		if !authorized {
			return errors.New("PROJECT_APP_NOT_AUTHORIZED")
		}
	}
	return nil
}

func workspaceAppAuthorized(snapshot WorkspaceSnapshot, platform, kind, app string) bool {
	if app == "" {
		return false
	}
	if slices.Contains(snapshot.AllowedApps[platform], app) {
		return true
	}
	for key, value := range snapshot.Apps {
		if value == app && (key == platform || key == platform+":"+kind) {
			return true
		}
	}
	return false
}
