package orchestrator

import (
	"context"
	"errors"
	"maps"
	"strings"

	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/webview"
)

// AgentWebPort reads the Harmony WebView debug port from the registered
// workspace configuration for the exact foreground app.
func (o *Orchestrator) AgentWebPort(ctx context.Context, workspace, app string) (int, error) {
	if o == nil || o.Store == nil || o.Workers == nil {
		return 0, errors.New("WORKER_UNAVAILABLE")
	}
	if strings.TrimSpace(workspace) == "" || strings.TrimSpace(app) == "" {
		return 0, errors.New("WEBVIEW_SCOPE_REQUIRED")
	}
	if !webview.ValidApp(app) {
		return 0, errors.New("WEBVIEW_APP_ID_INVALID")
	}
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return 0, err
	}
	snapshot := WorkspaceSnapshot{
		Applications:       w.Applications,
		AppID:              w.AppID,
		NetworkEnvironment: w.NetworkEnvironment,
		Apps:               maps.Clone(w.Apps),
		AllowedApps:        w.AllowedApps,
		BackendOrigins:     w.BackendOrigins,
		Policy:             maps.Clone(w.Policy),
	}
	if scoped, allowed := harmonyWorkspaceApp(snapshot, app); scoped && !allowed {
		return 0, errors.New("APP_NOT_AUTHORIZED")
	}
	values, err := (&envvars.Service{Store: o.Store}).Resolve(ctx, workspace)
	if err != nil {
		return 0, err
	}
	return o.Workers.ProjectWebviewPort(ctx, w.Root, app, snapshot, values)
}

func harmonyWorkspaceApp(snapshot WorkspaceSnapshot, app string) (bool, bool) {
	if workspaceConfigAppAuthorized(snapshot, "harmony", "", app) {
		return true, true
	}
	for _, installed := range snapshot.Applications {
		for key := range installed.Targets {
			if targetKeyMatchesPlatform(key, "harmony", "") {
				return true, false
			}
		}
	}
	for key := range snapshot.Apps {
		if targetKeyMatchesPlatform(key, "harmony", "") {
			return true, false
		}
	}
	return len(snapshot.AllowedApps["harmony"]) > 0, false
}
