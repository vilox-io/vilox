package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/recording"
	"dev.vilox/engine/internal/workersup"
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

type CaseParseError struct {
	Line    int    `json:"line"`
	Message string `json:"message"`
}

type CaseOutline struct {
	Title     string           `json:"title"`
	Platforms []string         `json:"platforms"`
	Editable  bool             `json:"editable"`
	Steps     []recording.Step `json:"steps"`
	BodyStart int              `json:"bodyStart"`
	BodyEnd   int              `json:"bodyEnd"`
	Indent    string           `json:"indent"`
	Errors    []CaseParseError `json:"errors"`
}

// outlineCase runs the Worker's TypeScript outline subcommand. The Worker
// reads the same workspace file that case.read returns, so source ranges and
// diagnostics refer to the exact bytes on disk.
func (o *Orchestrator) outlineCase(ctx context.Context, file string) (CaseOutline, error) {
	if o.Workers == nil || o.Workers.Node == "" || o.Workers.Bootstrap == "" {
		return CaseOutline{}, errors.New("WORKER_UNAVAILABLE")
	}
	base := filepath.Dir(o.Workers.Bootstrap)
	outline := filepath.Join(base, "outline.js")
	if _, err := os.Stat(outline); err != nil {
		return CaseOutline{}, err
	}
	command := exec.CommandContext(ctx, o.Workers.Node, outline, file)
	command.Dir = base
	command.Env = os.Environ()
	output, err := command.Output()
	if err != nil {
		return CaseOutline{}, err
	}
	var result CaseOutline
	if err := json.Unmarshal(output, &result); err != nil {
		return CaseOutline{}, err
	}
	return result, nil
}
