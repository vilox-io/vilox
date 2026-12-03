package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
)

type WorkspaceSnapshot struct {
	NetworkEnvironment *contracts.NetworkEnvironment `json:"networkEnvironment,omitempty"`
	Apps               map[string]string             `json:"apps"`
	AllowedApps        map[string][]string           `json:"allowedApps"`
	BackendOrigins     []string                      `json:"backendOrigins"`
	Policy             map[string]any                `json:"policy,omitempty"`
}

func (o *Orchestrator) Collect(ctx context.Context, workspace string, entries []string, config map[string]any, project string) (workersup.Definition, error) {
	return o.collectTypeScript(ctx, workspace, entries, nil, config, project)
}
func (o *Orchestrator) CollectSource(ctx context.Context, workspace, source string, config map[string]any, project string) (workersup.Definition, error) {
	return o.collectTypeScript(ctx, workspace, nil, &source, config, project)
}
func (o *Orchestrator) collectTypeScript(ctx context.Context, workspace string, entries []string, source *string, config map[string]any, project string) (workersup.Definition, error) {
	w, e := o.Workspace(ctx, workspace)
	if e != nil {
		return workersup.Definition{}, e
	}
	if config == nil {
		config = map[string]any{}
	}
	copyConfig := map[string]any{}
	for k, v := range config {
		if k == "workspaceSnapshot" || k == "authoring" || k == "projectSelection" || k == "selectedProject" {
			return workersup.Definition{}, errors.New("RESERVED_DEFINITION_CONFIG_KEY")
		}
		copyConfig[k] = v
	}
	snapshot := WorkspaceSnapshot{Apps: maps.Clone(w.Apps), AllowedApps: w.AllowedApps, BackendOrigins: w.BackendOrigins, NetworkEnvironment: w.NetworkEnvironment, Policy: maps.Clone(w.Policy)}
	if project != "" {
		copyConfig["projectSelection"] = project
	}
	copyConfig["workspaceSnapshot"] = snapshot
	copyConfig["authoring"] = map[string]any{"kind": "typescript", "entryPoints": append([]string{}, entries...)}
	baselines, e := o.Store.List(ctx, "baseline", workspace)
	if e != nil {
		return workersup.Definition{}, e
	}
	frozenBaselines := map[string]any{}
	for _, raw := range baselines {
		var baseline map[string]any
		if json.Unmarshal(raw, &baseline) != nil {
			return workersup.Definition{}, errors.New("BASELINE_CORRUPT")
		}
		name, _ := baseline["name"].(string)
		frozenBaselines[name] = baseline
	}
	copyConfig["frozenBaselines"] = frozenBaselines
	var d workersup.Definition
	if source == nil {
		d, e = o.Workers.Collect(ctx, workspace, w.Root, entries, copyConfig)
	} else {
		copyConfig["authoring"] = map[string]any{"kind": "typescript", "sourceHash": workersup.Hash([]byte(*source))}
		d, e = o.Workers.CollectSource(ctx, workspace, w.Root, *source, copyConfig)
	}
	if e != nil {
		return d, e
	}
	snapshot, e = projectWorkspaceSnapshot(d, project, snapshot)
	if e != nil {
		return d, e
	}
	b, _ := json.Marshal(snapshot)
	var expected any
	json.Unmarshal(b, &expected)
	if !reflect.DeepEqual(d.Config["workspaceSnapshot"], expected) {
		return d, errors.New("AUTHOR_CONFIG_SCOPE_MISMATCH")
	}
	return d, nil
}
func (o *Orchestrator) frozenWorkspace(ctx context.Context, a contracts.Attempt, w contracts.Workspace) (contracts.Workspace, error) {
	run, err := o.Status(ctx, w.WorkspaceID, a.RunID)
	if err != nil {
		return w, err
	}
	if run.Kind == "exploration" {
		var definition ExplorationDefinition
		if _, err := o.Store.Get(ctx, "exploration_definition", a.DefinitionHash, &definition); err != nil {
			return w, err
		}
		if definition.Workspace.WorkspaceID != w.WorkspaceID {
			return w, errors.New("DEFINITION_WORKSPACE_SCOPE_MISSING")
		}
		w.Apps = definition.Workspace.Apps
		w.AllowedApps = definition.Workspace.AllowedApps
		w.BackendOrigins = definition.Workspace.BackendOrigins
		w.Policy = definition.Workspace.Policy
		w.NetworkEnvironment = definition.Workspace.NetworkEnvironment
		return w, nil
	}
	var def workersup.Definition
	if _, e := o.Store.Get(ctx, "definition", a.DefinitionHash, &def); e != nil {
		return w, e
	}
	raw, e := json.Marshal(def.Config["workspaceSnapshot"])
	if e != nil {
		return w, e
	}
	var snapshot WorkspaceSnapshot
	if e = json.Unmarshal(raw, &snapshot); e != nil || snapshot.Apps == nil {
		return w, errors.New("DEFINITION_WORKSPACE_SCOPE_MISSING")
	}
	w.Apps = snapshot.Apps
	w.AllowedApps = snapshot.AllowedApps
	w.BackendOrigins = snapshot.BackendOrigins
	if snapshot.Policy != nil {
		w.Policy = snapshot.Policy
	}
	w.NetworkEnvironment = snapshot.NetworkEnvironment
	return w, nil
}
