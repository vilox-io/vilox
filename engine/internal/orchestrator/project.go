package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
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
// Compare the worker's returned scope with the independently derived snapshot.
func projectWorkspaceSnapshot(def workersup.Definition, requested string, snapshot WorkspaceSnapshot) (WorkspaceSnapshot, error) {
	project, err := definitionProject(def)
	if err != nil {
		return snapshot, err
	}
	if project == nil {
		if requested != "" {
			return snapshot, errors.New("PROJECT_NOT_FOUND")
		}
		return snapshot, nil
	}
	if requested == "" || project.Name != requested {
		return snapshot, errors.New("PROJECT_SELECTION_MISMATCH")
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
			return snapshot, errors.New("PROJECT_APP_NOT_AUTHORIZED")
		}
		snapshot.Apps = maps.Clone(snapshot.Apps)
		for key := range snapshot.Apps {
			if strings.HasPrefix(key, project.Platform+":") {
				delete(snapshot.Apps, key)
			}
		}
		snapshot.Apps[project.Platform] = app
	}
	return snapshot, nil
}

func (o *Orchestrator) validateProjectDevices(ctx context.Context, def workersup.Definition, devices []string) error {
	project, err := definitionProject(def)
	if err != nil || project == nil {
		return err
	}
	for _, id := range devices {
		device, err := o.Authority.Device(ctx, id)
		if err != nil {
			return err
		}
		if device.Platform != project.Platform {
			return errors.New("PROJECT_DEVICE_PLATFORM_MISMATCH")
		}
		if len(project.DeviceIDs) != 0 && !slices.Contains(project.DeviceIDs, id) {
			return errors.New("PROJECT_DEVICE_NOT_SELECTED")
		}
	}
	return nil
}
