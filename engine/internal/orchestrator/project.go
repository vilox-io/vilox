package orchestrator

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/redact"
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
	// Project definitions, including unselected projects, travel with the
	// worker snapshot. Credentials must be supplied by the plugin account.
	if projects, ok := def.Config["projects"].([]any); ok {
		for _, raw := range projects {
			value, _ := raw.(map[string]any)
			if redact.SensitiveValue(value["providers"], nil) {
				return errors.New("PROVIDER_PARAMETERS_SENSITIVE")
			}
		}
	}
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

// A project supplies a package default for an unbound test. Resolve its
// logical owner without changing the workspace's primary mapping.
func (snapshot WorkspaceSnapshot) projectDefault(project *contracts.AuthorProject) (string, error) {
	if project == nil {
		return snapshot.AppID, nil
	}
	pkg, _ := project.Use["app"].(string)
	if pkg == "" {
		return snapshot.AppID, nil
	}
	matches := func(targets map[string]string) bool {
		for key, target := range targets {
			if target == pkg && targetKeyMatchesPlatform(key, project.Platform, "") {
				return true
			}
		}
		return false
	}
	if matches(snapshot.Apps) {
		return snapshot.AppID, nil
	}
	var found string
	for _, app := range snapshot.Applications {
		if matches(app.Targets) {
			if found != "" && found != app.ID {
				return "", errors.New("CASE_APPLICATION_CONFLICT")
			}
			found = app.ID
		}
	}
	if found == "" {
		return "", errors.New("PROJECT_APP_NOT_AUTHORIZED")
	}
	return found, nil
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

func (snapshot WorkspaceSnapshot) appTargets(appID string) (map[string]string, bool) {
	if appID == "" {
		return snapshot.Apps, true
	}
	return contracts.ApplicationTargets(snapshot.Applications, snapshot.AppID, snapshot.Apps, appID)
}

// resolveRunApp selects the platform package for one cell. A packaged case
// names a logical application: its package is always taken from the configured
// application mapping, never from the case manifest itself. Additional logical
// applications are checked before the primary application. Generic cases keep
// the workspace default selection.
func (snapshot WorkspaceSnapshot) resolveRunApp(device contracts.Device, caseAppID string) (string, error) {
	targets, found := snapshot.appTargets(caseAppID)
	if !found {
		return "", errors.New("APP_NOT_AUTHORIZED")
	}
	if target := contracts.AppID(targets, device.Platform, device.Kind); target != "" {
		return target, nil
	}
	return "", errors.New("WORKSPACE_APP_NOT_DECLARED")
}
