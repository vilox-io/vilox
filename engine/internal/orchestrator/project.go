package orchestrator

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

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
		if !workspaceConfigAppAuthorized(snapshot, project.Platform, "", app) {
			return errors.New("PROJECT_APP_NOT_AUTHORIZED")
		}
	}
	return nil
}

func targetKeyMatchesPlatform(key, platform, kind string) bool {
	if key == platform {
		return true
	}
	if kind != "" {
		return key == platform+":"+kind
	}
	remaining, ok := strings.CutPrefix(key, platform+":")
	return ok && (remaining == "physical" || remaining == "simulator")
}

func workspaceDeclaredApp(snapshot WorkspaceSnapshot, platform, kind, app string) bool {
	if app == "" {
		return false
	}
	for key, value := range snapshot.Apps {
		if value == app && targetKeyMatchesPlatform(key, platform, kind) {
			return true
		}
	}
	for _, application := range snapshot.Applications {
		for key, value := range application.Targets {
			if value == app && targetKeyMatchesPlatform(key, platform, kind) {
				return true
			}
		}
	}
	return false
}

// workspaceConfigAppAuthorized covers operations without one cell target:
// direct plugin invocation and project-scope validation. A workspace owns
// every package explicitly mapped by its primary or additional applications.
func workspaceConfigAppAuthorized(snapshot WorkspaceSnapshot, platform, kind, app string) bool {
	if app == "" {
		return false
	}
	if slices.Contains(snapshot.AllowedApps[platform], app) {
		return true
	}
	return workspaceDeclaredApp(snapshot, platform, kind, app)
}

// workspaceAppAuthorized limits one running cell to its own resolved package
// and packages explicitly listed as auxiliary apps. Declaring another logical
// application in the workspace must not grant this cell access to it.
func workspaceAppAuthorized(snapshot WorkspaceSnapshot, platform, kind, ownApp, app string) bool {
	if app == "" {
		return false
	}
	if ownApp != "" && app == ownApp && workspaceDeclaredApp(snapshot, platform, kind, ownApp) {
		return true
	}
	return slices.Contains(snapshot.AllowedApps[platform], app)
}

func definitionWorkspaceSnapshot(def workersup.Definition) WorkspaceSnapshot {
	raw, err := json.Marshal(def.Config["workspaceSnapshot"])
	if err != nil {
		return WorkspaceSnapshot{}
	}
	var snapshot WorkspaceSnapshot
	if json.Unmarshal(raw, &snapshot) != nil {
		return WorkspaceSnapshot{}
	}
	return snapshot
}

func workspaceDefaultApp(snapshot WorkspaceSnapshot, device contracts.Device) (string, error) {
	if app := snapshot.Apps[device.Platform+":"+device.Kind]; app != "" {
		return app, nil
	}
	if app := snapshot.Apps[device.Platform]; app != "" {
		return app, nil
	}
	return "", errors.New("WORKSPACE_APP_NOT_DECLARED")
}

func applicationTarget(application contracts.Application, platform, kind string) string {
	if target := application.Targets[platform+":"+kind]; target != "" {
		return target
	}
	return application.Targets[platform]
}

// resolveRunApp selects the platform package for one cell. A packaged case
// names a logical application: its package is always taken from the configured
// application mapping, never from the case manifest itself. Additional logical
// applications are checked before the primary application. Generic cases keep
// the workspace default selection.
func resolveRunApp(def workersup.Definition, device contracts.Device, caseAppID string) (string, error) {
	snapshot := definitionWorkspaceSnapshot(def)
	if caseAppID == "" {
		return workspaceDefaultApp(snapshot, device)
	}
	for _, application := range snapshot.Applications {
		if application.ID != caseAppID {
			continue
		}
		if target := applicationTarget(application, device.Platform, device.Kind); target != "" {
			return target, nil
		}
		return "", errors.New("WORKSPACE_APP_NOT_DECLARED")
	}
	if snapshot.AppID != "" {
		if caseAppID != snapshot.AppID {
			return "", errors.New("APP_NOT_AUTHORIZED")
		}
		return workspaceDefaultApp(snapshot, device)
	}
	// Workspaces created before logical AppID existed may only have package
	// mappings. Match the frozen package set and still launch the mapping
	// resolved for this device instead of the case manifest value itself.
	for _, mapped := range snapshot.Apps {
		if mapped == caseAppID {
			return workspaceDefaultApp(snapshot, device)
		}
	}
	return "", errors.New("APP_NOT_AUTHORIZED")
}
