package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/resourceinjection"
	"github.com/vilox-io/vilox/engine/internal/resources"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

func (o *Orchestrator) resolveRunBindings(ctx context.Context, w contracts.Workspace, caseEntries []string, app contracts.RunApp, plan *runMatrix) (contracts.RunBindings, error) {
	manager := plan.providers.manager
	bound := contracts.RunBindings{
		Plugins: []contracts.CatalogEntryRef{}, Resources: []contracts.ResourceBinding{}, Cases: []contracts.CatalogEntryRef{},
	}
	dependencies, err := collectCaseDependencies(manager, plan.providers.selection, w.Root, caseEntries)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	resourcesBound, err := o.resolveBindingResources(ctx, w.WorkspaceID, app, dependencies.resources)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	for _, entry := range sortedCaseEntries(dependencies.cases) {
		bound.Cases = append(bound.Cases, entry)
	}
	bound.Providers = plan.providers.snapshots
	bound.Plugins = append(bound.Plugins, dependencies.plugins...)
	bound.Resources = resourcesBound
	sortRunBindings(bound)
	return bound, nil
}

func sortRunBindings(bound contracts.RunBindings) {
	sort.Slice(bound.Plugins, func(i, j int) bool {
		return workspaceEntryKey(bound.Plugins[i]) < workspaceEntryKey(bound.Plugins[j])
	})
	sort.Slice(bound.Resources, func(i, j int) bool {
		if bound.Resources[i].Input != bound.Resources[j].Input {
			return bound.Resources[i].Input < bound.Resources[j].Input
		}
		return workspaceEntryKey(bound.Resources[i].EntryRef) < workspaceEntryKey(bound.Resources[j].EntryRef)
	})
	sort.Slice(bound.Cases, func(i, j int) bool {
		return workspaceEntryKey(bound.Cases[i]) < workspaceEntryKey(bound.Cases[j])
	})
}

// Expand the local dependency graph identically for preflight and dispatch.
// Resolving a build or fetching remote content belongs to dispatch.
func collectCaseDependencies(manager extensions.Manager, selection extensions.WorkspaceSelection, root string, caseEntries []string) (*caseDependencyWalker, error) {
	pluginEntries := map[string]extensions.WorkspaceEntry{}
	resourceBindings := map[string]contracts.ResourceBinding{}
	caseEntriesByID := map[string]contracts.CatalogEntryRef{}
	dependencies := newCaseDependencyWalker(manager, root, selection, pluginEntries, resourceBindings, caseEntriesByID)
	hasLocalCase := false
	for _, entry := range caseEntries {
		manifest, found, err := caseManifestForEntry(root, entry)
		if err != nil {
			return nil, err
		}
		if !found {
			hasLocalCase = true
			continue
		}
		caseEntry, err := enabledWorkspaceCase(selection, manifest.ID)
		if err != nil {
			return nil, err
		}
		if caseEntry.Entry.EntryID == "" {
			if !strings.HasPrefix(filepath.ToSlash(entry), "cases/"+manifest.ID+"/") {
				return nil, fmt.Errorf("CASE_BINDING_NOT_SELECTED: %s", manifest.ID)
			}
			if err := dependencies.walkLocalCase(manifest); err != nil {
				return nil, err
			}
			continue
		}
		if err := dependencies.walkCase(manifest, caseEntry); err != nil {
			return nil, err
		}
	}
	if hasLocalCase {
		if err := dependencies.addLocalCaseWorkspace(); err != nil {
			return nil, err
		}
	}
	return dependencies, nil
}

func caseManifestForEntry(root, entry string) (casepkg.Manifest, bool, error) {
	absolute := filepath.Join(root, filepath.FromSlash(entry))
	root, err := filepath.Abs(root)
	if err != nil {
		return casepkg.Manifest{}, false, err
	}
	directory := filepath.Dir(absolute)
	for {
		manifestPath := filepath.Join(directory, casepkg.ManifestName)
		if _, err := os.Stat(manifestPath); err == nil {
			manifest, err := casepkg.LoadManifest(directory)
			if err != nil {
				return casepkg.Manifest{}, false, err
			}
			for _, file := range manifest.Files {
				if file.Kind == casepkg.KindCase && filepath.ToSlash(filepath.Clean(file.Target)) == filepath.ToSlash(filepath.Clean(entry)) {
					return manifest, true, nil
				}
			}
			return casepkg.Manifest{}, false, fmt.Errorf("RUN_CASE_NOT_IN_MANIFEST: %s", entry)
		} else if !errors.Is(err, os.ErrNotExist) {
			return casepkg.Manifest{}, false, err
		}
		if directory == root {
			break
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			break
		}
		directory = parent
	}
	return casepkg.Manifest{}, false, nil
}

func enabledWorkspaceCase(selection extensions.WorkspaceSelection, caseID string) (extensions.WorkspaceEntry, error) {
	var matched *extensions.WorkspaceEntry
	for index := range selection.Entries {
		entry := selection.Entries[index]
		if entry.Entry.Kind != "case" || entry.Entry.EntryID != caseID {
			continue
		}
		if !entry.Enabled {
			return extensions.WorkspaceEntry{}, fmt.Errorf("CASE_BINDING_DISABLED: %s", caseID)
		}
		if matched != nil {
			return extensions.WorkspaceEntry{}, errors.New("RUN_BINDING_CASE_AMBIGUOUS")
		}
		matched = &entry
	}
	if matched == nil {
		return extensions.WorkspaceEntry{}, nil
	}
	return *matched, nil
}

func dependencyPluginEntry(selection extensions.WorkspaceSelection, dependency contracts.CatalogEntryRef) (extensions.WorkspaceEntry, error) {
	if dependency.Kind != "plugin" || dependency.SourceID == "" || dependency.EntryID == "" || dependency.Revision == "" || dependency.Version == "" {
		return extensions.WorkspaceEntry{}, errors.New("RUN_BINDING_DEPENDENCY_INVALID")
	}
	for _, entry := range selection.Entries {
		if workspaceEntryKey(entry.Entry) != workspaceEntryKey(dependency) {
			continue
		}
		if !entry.Enabled {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_PLUGIN_DISABLED: %s", dependency.EntryID)
		}
		if entry.Entry.Version != dependency.Version {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_PLUGIN_VERSION_MISMATCH: %s", dependency.EntryID)
		}
		if entry.Entry.Revision != dependency.Revision {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_PLUGIN_REVISION_MISMATCH: %s", dependency.EntryID)
		}
		if dependency.PackageDigest != "" && entry.Entry.PackageDigest != dependency.PackageDigest {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_PLUGIN_DIGEST_MISMATCH: %s", dependency.EntryID)
		}
		return entry, nil
	}
	return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_PLUGIN_NOT_SELECTED: %s", dependency.EntryID)
}

func dependencyCaseEntry(selection extensions.WorkspaceSelection, dependency contracts.CatalogEntryRef) (extensions.WorkspaceEntry, error) {
	if dependency.Kind != "case" || dependency.SourceID == "" || dependency.EntryID == "" || dependency.Revision == "" {
		return extensions.WorkspaceEntry{}, errors.New("RUN_BINDING_DEPENDENCY_INVALID")
	}
	for _, entry := range selection.Entries {
		if workspaceEntryKey(entry.Entry) != workspaceEntryKey(dependency) {
			continue
		}
		if !entry.Enabled {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_CASE_DISABLED: %s", dependency.EntryID)
		}
		if entry.Entry.Version != dependency.Version {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_CASE_VERSION_MISMATCH: %s", dependency.EntryID)
		}
		if entry.Entry.Revision != dependency.Revision {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_CASE_REVISION_MISMATCH: %s", dependency.EntryID)
		}
		if dependency.PackageDigest != "" && entry.Entry.PackageDigest != dependency.PackageDigest {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_CASE_DIGEST_MISMATCH: %s", dependency.EntryID)
		}
		return entry, nil
	}
	return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_CASE_NOT_SELECTED: %s", dependency.EntryID)
}

func buildInput(workspace string, app contracts.RunApp) resources.BuildInput {
	return resources.BuildInput{
		Workspace: workspace, Platform: app.Platform, Source: app.Source, Build: app.Build, Commit: app.Commit,
	}
}

func (o *Orchestrator) resolveBindingResources(ctx context.Context, workspace string, app contracts.RunApp, selected map[string]contracts.ResourceBinding) ([]contracts.ResourceBinding, error) {
	if len(selected) == 0 {
		return []contracts.ResourceBinding{}, nil
	}
	if o.Protocol == nil || o.Protocol.Resources == nil {
		return nil, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
	}
	bindings := make([]contracts.ResourceBinding, 0, len(selected))
	for _, binding := range selected {
		bindings = append(bindings, binding)
	}
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].Input < bindings[j].Input })
	return o.Protocol.Resources.ResolveRunResources(ctx, workspace, buildInput(workspace, app), bindings)
}

func (o *Orchestrator) replayBindings(ctx context.Context, workspace string, run *rundir.Run) (contracts.RunBindings, error) {
	bindings, err := rundir.ReadBindings(run.Root(), run.ID())
	if err != nil {
		return contracts.RunBindings{}, err
	}
	manager := extensions.Manager{Root: o.Store.Root, WorkspaceID: workspace, WorkspaceStore: o.Store, Kind: "cli"}
	selection, err := manager.WorkspaceSelection(ctx, workspace)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	runtime := manager.Executor()
	var missing []string
	for i, p := range bindings.Providers {
		if p.Problem == "" {
			if _, _, err := runtime.VerifyProvider(p); err != nil {
				bindings.Providers[i].Problem = "PROVIDER_REPLAY_UNAVAILABLE"
			}
		}
	}
	// An archived business action may consume this workspace's environment
	// and private settings. A cached executable is not an execution grant.
	// Credential-free standard providers above use their immutable package.
	enabled := make(map[string]bool)
	for _, entry := range selection.Entries {
		if entry.Entry.Kind == "plugin" && entry.Enabled {
			enabled[workspaceEntryKey(entry.Entry)] = true
		}
	}
	// Loose scripts archive every enabled business plugin. A new replay can
	// only bind the intersection with today's grants. An unavailable action
	// then fails at its own call site, without blocking an unrelated UI cell.
	authorized := bindings.Plugins[:0]
	for _, binding := range bindings.Plugins {
		if !enabled[workspaceEntryKey(binding)] {
			continue
		}
		if binding.PackageDigest == "" {
			missing = append(missing, "plugin:"+binding.EntryID+"@"+binding.Version+":missing-digest")
			continue
		}
		runtime.ExpectedPackageDigest = binding.PackageDigest
		if _, err := runtime.VerifiedVersion(binding.EntryID, binding.Version); err != nil {
			missing = append(missing, "plugin:"+binding.EntryID+"@"+binding.Version)
			continue
		}
		authorized = append(authorized, binding)
	}
	bindings.Plugins = authorized
	for _, binding := range bindings.Resources {
		if o.Protocol == nil || o.Protocol.Resources == nil || !o.Protocol.Resources.HasLocked(ctx, workspace, binding) {
			missing = append(missing, "resource:"+binding.EntryRef.EntryID+"@"+binding.ResolvedRevision)
		}
	}
	// Reproduction reads archived input files, independent of current case installation.
	if len(bindings.Cases) > 0 {
		inputs, err := rundir.ReadInputsManifest(run.Dir())
		if err != nil {
			return contracts.RunBindings{}, err
		}
		if len(inputs.Files) == 0 {
			missing = append(missing, "case:archived-inputs")
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return contracts.RunBindings{}, errors.New("RUN_REPLAY_BINDINGS_MISSING: " + missingBindingText(missing))
	}
	return bindings, nil
}

func boundPluginRef(bindings contracts.RunBindings, pluginID string) (contracts.CatalogEntryRef, bool) {
	for _, binding := range bindings.Plugins {
		if binding.EntryID == pluginID {
			return binding, true
		}
	}
	return contracts.CatalogEntryRef{}, false
}

func boundResourceInput(bindings []contracts.ResourceBinding, pluginID, actionID, inputName string) (contracts.ResourceBinding, bool) {
	reference := pluginID + ":" + actionID + "/" + inputName
	for _, binding := range bindings {
		if binding.Input == reference {
			return binding, true
		}
	}
	return contracts.ResourceBinding{}, false
}

func workspaceEntryKey(entry contracts.CatalogEntryRef) string {
	return entry.SourceID + "\x00" + entry.Kind + "\x00" + entry.EntryID
}

func sortedCaseEntries(entries map[string]contracts.CatalogEntryRef) []contracts.CatalogEntryRef {
	result := make([]contracts.CatalogEntryRef, 0, len(entries))
	for _, entry := range entries {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		return workspaceEntryKey(result[i]) < workspaceEntryKey(result[j])
	})
	return result
}

func missingBindingText(missing []string) string {
	return strings.Join(missing, ", ")
}

// injectActionResources uses the bindings resolved for one invocation: frozen
// bindings for a case attempt and prepared workspace bindings for a direct
// call. Both paths share the same action resource injection.
func (o *Orchestrator) injectActionResources(ctx context.Context, workspace string,
	plugin extensions.Installed, action extensions.Action, input map[string]any, bindings *contracts.RunBindings) (map[string]any, error) {
	if len(action.ResourceInputs) == 0 {
		return input, nil
	}
	for _, resource := range action.ResourceInputs {
		if err := resourceinjection.CheckInput(resource, input); err != nil {
			return nil, err
		}
	}
	var bound []contracts.ResourceBinding
	if bindings != nil {
		bound = bindings.Resources
	}
	for _, resource := range action.ResourceInputs {
		binding, found := boundResourceInput(bound, plugin.ID, action.ID, resource.Name)
		if !found {
			if resource.Required {
				return nil, fmt.Errorf("PLUGIN_ACTION_RESOURCE_INPUT_UNBOUND: %s", resource.Name)
			}
			continue
		}
		var err error
		if o.Protocol == nil || o.Protocol.Resources == nil {
			return nil, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
		}
		input, err = (resourceinjection.Manager{Resources: o.Protocol.Resources}).Inject(ctx, workspace, action, resource, binding, input)
		if err != nil {
			return nil, err
		}
	}
	return input, nil
}

func actionResourceBindings(selection extensions.WorkspaceSelection, pluginID string, action extensions.Action) (map[string]contracts.ResourceBinding, error) {
	selected := make(map[string]contracts.ResourceBinding, len(action.ResourceInputs))
	for _, resource := range action.ResourceInputs {
		binding, found := boundResourceInput(selection.Bindings, pluginID, action.ID, resource.Name)
		if !found {
			continue
		}
		entry, err := dependencyResourceEntry(selection, binding.EntryRef)
		if err != nil {
			return nil, err
		}
		if err := validateResourceBindingForEntry(binding.Input, binding, entry.Entry); err != nil {
			return nil, err
		}
		selected[binding.Input] = binding
	}
	return selected, nil
}
