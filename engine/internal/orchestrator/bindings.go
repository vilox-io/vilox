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

type RunReplayBinding struct {
	RunID    string                   `json:"runId"`
	Bindings contracts.RunBindings    `json:"bindings"`
	App      RunApp                   `json:"app"`
	Commits  map[string]rundir.Commit `json:"commits,omitempty"`
	Missing  []string                 `json:"missing"`
}

func (o *Orchestrator) ResolveRunBindings(ctx context.Context, workspace string, cases []string, app RunApp) (contracts.RunBindings, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	_, entries, err := resolveRunCases(w.Root, cases)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	return o.resolveRunBindings(ctx, workspace, entries, app)
}

func (o *Orchestrator) resolveRunBindings(ctx context.Context, workspace string, caseEntries []string, app RunApp) (contracts.RunBindings, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	manager := extensions.Manager{Root: o.Store.Root, WorkspaceStore: o.Store, Kind: "cli"}
	selection, err := manager.WorkspaceSelection(ctx, workspace)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	bound := contracts.RunBindings{
		Plugins: []contracts.CatalogEntryRef{}, Resources: []contracts.ResourceBinding{}, Cases: []contracts.CatalogEntryRef{},
	}
	pluginEntries := map[string]extensions.WorkspaceEntry{}
	resourceBindings := map[string]contracts.ResourceBinding{}
	caseEntriesByID := map[string]contracts.CatalogEntryRef{}
	dependencies := newCaseDependencyWalker(manager, w.Root, selection, pluginEntries, resourceBindings, caseEntriesByID)
	hasLocalCase := false
	for _, entry := range caseEntries {
		manifest, found, err := caseManifestForEntry(w.Root, entry)
		if err != nil {
			return contracts.RunBindings{}, err
		}
		if !found {
			hasLocalCase = true
			continue
		}
		caseEntry, err := enabledWorkspaceCase(selection, manifest.ID)
		if err != nil {
			return contracts.RunBindings{}, err
		}
		if err := dependencies.walkCase(manifest, caseEntry); err != nil {
			return contracts.RunBindings{}, err
		}
	}
	var localPluginIDs []string
	if hasLocalCase {
		var err error
		localPluginIDs, err = dependencies.addLocalCaseWorkspace(w.Plugins)
		if err != nil {
			return contracts.RunBindings{}, err
		}
	}
	plugins, err := resolveBindingPlugins(manager, pluginEntries, localPluginIDs)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	resourcesBound, err := o.resolveBindingResources(ctx, workspace, app, resourceBindings)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	for _, entry := range sortedCaseEntries(caseEntriesByID) {
		bound.Cases = append(bound.Cases, entry)
	}
	bound.Plugins = plugins
	bound.Resources = resourcesBound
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
	return bound, nil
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
		return extensions.WorkspaceEntry{}, fmt.Errorf("CASE_BINDING_NOT_SELECTED: %s", caseID)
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

func resolveBindingPlugins(manager extensions.Manager, entries map[string]extensions.WorkspaceEntry, localPluginIDs []string) ([]contracts.CatalogEntryRef, error) {
	if len(entries) == 0 && len(localPluginIDs) == 0 {
		return []contracts.CatalogEntryRef{}, nil
	}
	active, err := manager.List()
	if err != nil {
		return nil, err
	}
	activeByID := map[string]extensions.Installed{}
	for _, plugin := range active {
		activeByID[plugin.ID] = plugin
	}
	for _, pluginID := range localPluginIDs {
		current, found := activeByID[pluginID]
		if !found || !current.Enabled {
			return nil, fmt.Errorf("PLUGIN_BINDING_NOT_ACTIVE: %s", pluginID)
		}
		ref := contracts.CatalogEntryRef{
			SourceID: "local", EntryID: pluginID, Kind: "plugin",
			Version: current.Version, Revision: current.Version, DisplayName: current.Name,
		}
		entries[workspaceEntryKey(ref)] = extensions.WorkspaceEntry{Entry: ref, PluginID: pluginID}
	}
	pluginIDs := map[string]bool{}
	result := make([]contracts.CatalogEntryRef, 0, len(entries))
	for _, entry := range entries {
		pluginID := entry.PluginID
		if pluginID == "" {
			pluginID = entry.Entry.EntryID
		}
		if pluginID == "" || entry.Entry.Version == "" {
			return nil, errors.New("RUN_BINDING_PLUGIN_VERSION_REQUIRED")
		}
		if pluginIDs[pluginID] {
			return nil, errors.New("RUN_BINDING_CONFLICT")
		}
		pluginIDs[pluginID] = true
		versions, err := manager.Versions(pluginID)
		if err != nil {
			return nil, err
		}
		var installed *extensions.Installed
		for index := range versions {
			if versions[index].Version == entry.Entry.Version {
				installed = &versions[index]
				break
			}
		}
		if installed == nil {
			return nil, fmt.Errorf("PLUGIN_VERSION_NOT_INSTALLED: %s@%s", pluginID, entry.Entry.Version)
		}
		if !extensions.ProtocolCompatible(contracts.ProtocolVersion, installed.MinProtocol) {
			return nil, errors.New("PLUGIN_PROTOCOL_INCOMPATIBLE")
		}
		ref := entry.Entry
		if ref.PackageDigest != "" && ref.PackageDigest != installed.PackageDigest {
			return nil, fmt.Errorf("PLUGIN_PACKAGE_DIGEST_MISMATCH: %s", pluginID)
		}
		ref.PackageDigest = installed.PackageDigest
		ref.Version = installed.Version
		if ref.DisplayName == "" {
			ref.DisplayName = installed.Name
		}
		result = append(result, ref)
	}
	return result, nil
}

func (o *Orchestrator) resolveBindingResources(ctx context.Context, workspace string, app RunApp, selected map[string]contracts.ResourceBinding) ([]contracts.ResourceBinding, error) {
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
	return o.Protocol.Resources.ResolveRunResources(ctx, workspace, resources.BuildInput{
		Platform: app.Platform, Source: app.Source, Build: app.Build, Commit: app.Commit,
	}, bindings)
}

func (o *Orchestrator) ResolveReplayBindings(ctx context.Context, workspace, runID string) (RunReplayBinding, error) {
	w, err := o.Workspace(ctx, workspace)
	if err != nil {
		return RunReplayBinding{}, err
	}
	run, err := rundir.Open(w.Root, runID)
	if err != nil {
		return RunReplayBinding{}, err
	}
	bindings, err := rundir.ReadBindings(w.Root, runID)
	if err != nil {
		return RunReplayBinding{}, err
	}
	manager := extensions.Manager{Root: o.Store.Root, WorkspaceStore: o.Store, Kind: "cli"}
	plan := run.Plan()
	result := RunReplayBinding{
		RunID: runID, Bindings: bindings,
		App: RunApp{
			Platform: plan.App.Platform, Source: plan.App.Source, Build: plan.App.Build,
			Commit: plan.App.Commit, Path: plan.App.Path,
		},
		Commits: map[string]rundir.Commit{},
		Missing: []string{},
	}
	for source, commit := range plan.Commits {
		result.Commits[source] = commit
	}
	for _, binding := range bindings.Plugins {
		pluginID := binding.EntryID
		versions, err := manager.Versions(pluginID)
		if err != nil {
			result.Missing = append(result.Missing, "plugin:"+pluginID+"@"+binding.Version)
			continue
		}
		found := false
		for _, installed := range versions {
			if installed.Version == binding.Version && installed.PackageDigest == binding.PackageDigest {
				found = true
				break
			}
		}
		if !found {
			result.Missing = append(result.Missing, "plugin:"+pluginID+"@"+binding.Version)
		}
	}
	for _, binding := range bindings.Resources {
		if o.Protocol == nil || o.Protocol.Resources == nil || !o.Protocol.Resources.HasLocked(ctx, workspace, binding) {
			result.Missing = append(result.Missing, "resource:"+binding.EntryRef.EntryID+"@"+binding.ResolvedRevision)
		}
	}
	// Reproduction reads archived input files, independent of current case installation.
	if len(bindings.Cases) > 0 {
		inputs, err := rundir.ReadInputsManifest(run.Dir())
		if err != nil {
			return RunReplayBinding{}, err
		}
		if len(inputs.Files) == 0 {
			result.Missing = append(result.Missing, "case:archived-inputs")
		}
	}
	sort.Strings(result.Missing)
	return result, nil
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

func bindingKey(binding contracts.ResourceBinding) string {
	return binding.Input + "\x00" + workspaceEntryKey(binding.EntryRef)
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

func validateRunBindings(bindings contracts.RunBindings) error {
	for _, entry := range bindings.Plugins {
		if entry.Kind != "plugin" || entry.SourceID == "" || entry.EntryID == "" || entry.Revision == "" || entry.Version == "" {
			return errors.New("RUN_BINDINGS_INVALID")
		}
	}
	for _, binding := range bindings.Resources {
		if binding.Input == "" || binding.EntryRef.Kind != "resource" || binding.EntryRef.SourceID == "" || binding.EntryRef.EntryID == "" || binding.EntryRef.Revision == "" || binding.VersionPolicy == "" || binding.ResolvedRevision == "" {
			return errors.New("RUN_BINDINGS_INVALID")
		}
	}
	for _, entry := range bindings.Cases {
		if entry.Kind != "case" || entry.SourceID == "" || entry.EntryID == "" || entry.Revision == "" {
			return errors.New("RUN_BINDINGS_INVALID")
		}
	}
	return nil
}

func missingBindingText(missing []string) string {
	return strings.Join(missing, ", ")
}

// injectActionResources uses the frozen bindings of an attempt when present.
// A direct invocation resolves only its own declared workspace inputs.
func (o *Orchestrator) injectActionResources(ctx context.Context, manager extensions.Manager,
	plugin extensions.Installed, action extensions.Action, input map[string]any, frozen *contracts.RunBindings, app RunApp) (map[string]any, error) {
	workspace := manager.WorkspaceID
	if len(action.ResourceInputs) == 0 {
		return input, nil
	}
	for _, resource := range action.ResourceInputs {
		if err := resourceinjection.CheckInput(resource, input); err != nil {
			return nil, err
		}
	}
	if frozen == nil {
		active := contracts.RunBindings{}
		if workspace != "" {
			selection, err := manager.WorkspaceSelection(ctx, workspace)
			if err != nil {
				return nil, err
			}
			selected, err := actionResourceBindings(selection, plugin.ID, action)
			if err != nil {
				return nil, err
			}
			active.Resources, err = o.resolveBindingResources(ctx, workspace, app, selected)
			if err != nil {
				return nil, err
			}
		}
		frozen = &active
	}
	for _, resource := range action.ResourceInputs {
		binding, found := boundResourceInput(frozen.Resources, plugin.ID, action.ID, resource.Name)
		if !found {
			if resource.Required {
				return nil, fmt.Errorf("PLUGIN_ACTION_RESOURCE_INPUT_UNBOUND: %s", resource.Name)
			}
			continue
		}
		if o.Protocol == nil || o.Protocol.Resources == nil {
			return nil, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
		}
		injector := resourceinjection.Manager{Resources: o.Protocol.Resources}
		var err error
		input, err = injector.Inject(ctx, workspace, action, resource, binding, input)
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
