package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vilox-io/vilox-device/executiontrace"
	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/recording"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

type WorkspaceSnapshot struct {
	CaptureHosts       []string                      `json:"captureHosts"`
	Applications       []contracts.Application       `json:"applications,omitempty"`
	AppID              string                        `json:"appId,omitempty"`
	NetworkEnvironment *contracts.NetworkEnvironment `json:"networkEnvironment,omitempty"`
	Apps               map[string]string             `json:"apps"`
	AllowedApps        map[string][]string           `json:"allowedApps"`
	BackendOrigins     []string                      `json:"backendOrigins"`
	Policy             map[string]any                `json:"policy,omitempty"`
}

func (o *Orchestrator) Collect(ctx context.Context, workspace string, entries []string, config map[string]any, project string) (workersup.Definition, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return workersup.Definition{}, err
	}
	return o.collectTypeScript(ctx, w, entries, nil, config, project)
}

func (o *Orchestrator) CollectSource(ctx context.Context, workspace, source string, config map[string]any, project string) (workersup.Definition, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return workersup.Definition{}, err
	}
	return o.collectTypeScript(ctx, w, nil, &source, config, project)
}

func executionSnapshot(w contracts.Workspace) WorkspaceSnapshot {
	policy := maps.Clone(w.Policy)
	// Provider selections and catalog metadata belong to bindings.json.
	// The worker only consumes execution policies, e.g. system dialogs.
	delete(policy, "extensionSelection")
	return WorkspaceSnapshot{
		Applications: w.Applications, AppID: w.AppID, Apps: maps.Clone(w.Apps),
		AllowedApps: w.AllowedApps, BackendOrigins: w.BackendOrigins, Policy: policy,
		NetworkEnvironment: w.NetworkEnvironment, CaptureHosts: append([]string{}, w.CaptureHosts...),
	}
}

func (o *Orchestrator) collectTypeScript(ctx context.Context, w contracts.Workspace, entries []string, source *string, config map[string]any, project string) (workersup.Definition, error) {
	copyConfig := map[string]any{}
	for k, v := range config {
		if k == "workspaceSnapshot" || k == "authoring" || k == "projectSelection" || k == "selectedProject" {
			return workersup.Definition{}, errors.New("RESERVED_DEFINITION_CONFIG_KEY")
		}
		copyConfig[k] = v
	}
	snapshot := executionSnapshot(w)
	if project != "" {
		copyConfig["projectSelection"] = project
	}
	copyConfig["workspaceSnapshot"] = snapshot
	values, err := (&envvars.Service{Store: o.Store}).Resolve(ctx, w.WorkspaceID)
	if err != nil {
		return workersup.Definition{}, err
	}
	var d workersup.Definition
	if source == nil {
		d, err = o.Workers.Collect(ctx, w.Root, entries, copyConfig, values)
	} else {
		d, err = o.Workers.CollectSource(ctx, w.Root, *source, copyConfig, values)
	}
	if err != nil {
		return d, err
	}
	if e := validateProjectScope(d, snapshot); e != nil {
		// No consumer has received this definition yet. Release the collector
		// staging directory here instead of leaving it for startup recovery.
		o.Workers.ReleaseDefinition(d)
		return workersup.Definition{}, e
	}
	return d, nil
}

// A replay consumes archived inputs but cannot import a grant. Narrow the
// private adopted copy so the worker sees the same scope as the Engine.
func scopeReplay(definition *workersup.Definition, current contracts.Workspace) error {
	if definition.Config == nil {
		definition.Config = make(map[string]any)
	}
	if _, exists := definition.Config["workspaceSnapshot"]; !exists {
		// Early archives only stored the author configuration. Do not fill
		// missing app identities or grants from today's workspace.
		definition.Config["workspaceSnapshot"] = make(map[string]any)
	}
	snapshot, ok := definition.Config["workspaceSnapshot"].(map[string]any)
	if !ok || snapshot == nil {
		return errors.New("DEFINITION_WORKSPACE_SCOPE_INVALID")
	}
	if _, present := snapshot["captureHosts"]; !present {
		snapshot["captureHosts"] = append([]string{}, current.CaptureHosts...)
	}
	frozen := definitionWorkspaceSnapshot(*definition)
	for platform, apps := range frozen.AllowedApps {
		frozen.AllowedApps[platform] = slices.DeleteFunc(apps, func(pkg string) bool {
			return !slices.Contains(current.AllowedApps[platform], pkg)
		})
	}
	snapshot["allowedApps"] = frozen.AllowedApps
	snapshot["backendOrigins"] = slices.DeleteFunc(frozen.BackendOrigins, func(origin string) bool {
		return !slices.Contains(current.BackendOrigins, origin)
	})
	delete(frozen.Policy, "extensionSelection")
	if !systemDialogsAccepted(current) {
		if frozen.Policy == nil {
			frozen.Policy = map[string]any{}
		}
		frozen.Policy["systemDialogs"] = "manual"
	}
	snapshot["policy"] = frozen.Policy
	raw, err := os.ReadFile(definition.SnapshotPath)
	if err != nil {
		return err
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		return err
	}
	document["config"], err = json.Marshal(definition.Config)
	if err != nil {
		return err
	}
	raw, err = json.Marshal(document)
	if err != nil {
		return err
	}
	return os.WriteFile(definition.SnapshotPath, raw, 0600)
}

type CaseParseError struct {
	Line    int    `json:"line"`
	Message string `json:"message"`
}

type caseStatement struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type CaseOutline struct {
	UsesVision *bool              `json:"usesVision,omitempty"`
	Editable   bool               `json:"editable"`
	Steps      []recording.Step   `json:"steps"`
	BodyStart  int                `json:"bodyStart"`
	BodyEnd    int                `json:"bodyEnd"`
	Statements []caseStatement    `json:"statements"`
	Bindings   recording.Bindings `json:"bindings"`
	Indent     string             `json:"indent"`
	Errors     []CaseParseError   `json:"errors"`
}

// Always parse the supplied bytes. Only diagnostic consumers need the
// workspace's imported modules and TypeScript declarations.
func (o *Orchestrator) outlineCase(ctx context.Context, file, source string, diagnose bool) (CaseOutline, error) {
	defer executiontrace.Stage(ctx, "case.outline")()
	if o.Workers == nil || o.Workers.Node == "" || o.Workers.Bootstrap == "" {
		return CaseOutline{}, errors.New("WORKER_UNAVAILABLE")
	}
	base := filepath.Dir(o.Workers.Bootstrap)
	outline := filepath.Join(base, "outline.js")
	if _, err := os.Stat(outline); err != nil {
		return CaseOutline{}, err
	}
	command := exec.CommandContext(ctx, o.Workers.Node, outline, file, "--stdin")
	if !diagnose {
		command.Args = append(command.Args, "--structure")
	}
	command.Stdin = strings.NewReader(source)
	command.Dir = base
	command.Env = os.Environ()
	output, err := command.Output()
	if err != nil {
		return CaseOutline{}, err
	}
	var result CaseOutline
	// Keep numeric parameters in the same representation as API edits.
	if err := contracts.DecodeJSON(output, &result); err != nil {
		return CaseOutline{}, err
	}
	return result, nil
}

// Check a batch in one TypeScript program, using the same SDK bindings as the editor.
// A broken entry must not prevent unrelated entries from being collected.
func (o *Orchestrator) checkEntries(ctx context.Context, root string, entries []string) ([]string, map[string]CaseParseError, error) {
	if o.Workers == nil || o.Workers.Node == "" || o.Workers.Bootstrap == "" {
		return nil, nil, errors.New("WORKER_UNAVAILABLE")
	}
	dir, err := filepath.Abs(filepath.Dir(o.Workers.Bootstrap))
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(map[string]any{"root": root, "files": entries})
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, o.Workers.Node, filepath.Join(dir, "outline.js"), "--check-entries")
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		return nil, nil, err
	}
	var issues []*CaseParseError
	if json.Unmarshal(out, &issues) != nil || len(issues) != len(entries) {
		return nil, nil, errors.New("CASE_DIAGNOSTICS_INVALID")
	}
	valid := make([]string, 0, len(entries))
	result := map[string]CaseParseError{}
	for i, issue := range issues {
		if issue != nil {
			result[entries[i]] = *issue
		} else {
			valid = append(valid, entries[i])
		}
	}
	return valid, result, nil
}
