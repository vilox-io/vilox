package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"errors"
	"reflect"
)

type WorkspaceSnapshot struct {
	Apps           map[string]string   `json:"apps"`
	AllowedApps    map[string][]string `json:"allowedApps"`
	BackendOrigins []string            `json:"backendOrigins"`
}

func (o *Orchestrator) Collect(ctx context.Context, workspace string, entries []string, config map[string]any, flow string, inputs map[string]string) (workersup.Definition, error) {
	w, e := o.Workspace(ctx, workspace)
	if e != nil {
		return workersup.Definition{}, e
	}
	if config == nil {
		config = map[string]any{}
	}
	copyConfig := map[string]any{}
	for k, v := range config {
		if k == "workspaceSnapshot" || k == "authoring" {
			return workersup.Definition{}, errors.New("RESERVED_DEFINITION_CONFIG_KEY")
		}
		copyConfig[k] = v
	}
	snapshot := WorkspaceSnapshot{Apps: w.Apps, AllowedApps: w.AllowedApps, BackendOrigins: w.BackendOrigins}
	copyConfig["workspaceSnapshot"] = snapshot
	authoringKind := "typescript"
	if flow != "" {
		authoringKind = "flow"
		if len(entries) > 0 {
			authoringKind = "mixed"
		}
	}
	copyConfig["authoring"] = map[string]any{"kind": authoringKind, "flowSource": flow, "entryPoints": append([]string{}, entries...)}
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
	d, e := o.Workers.Collect(ctx, workspace, w.Root, entries, copyConfig, flow, inputs)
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
	return w, nil
}
