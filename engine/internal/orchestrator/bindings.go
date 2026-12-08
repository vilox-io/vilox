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
	return o.resolveRunBindings(ctx, workspace, entries, app, true)
}

func (o *Orchestrator) resolveRunBindings(ctx context.Context, workspace string, caseEntries []string, app RunApp, resolveBuild bool) (contracts.RunBindings, error) {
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
		caseEntriesByID[workspaceEntryKey(caseEntry.Entry)] = caseEntry.Entry
		for _, dependency := range manifest.Dependencies {
			switch dependency.Kind {
			case "plugin":
				entry, err := dependencyPluginEntry(selection, dependency)
				if err != nil {
					return contracts.RunBindings{}, err
				}
				key := workspaceEntryKey(entry.Entry)
				if previous, exists := pluginEntries[key]; exists && previous.Entry.Version != entry.Entry.Version {
					return contracts.RunBindings{}, errors.New("RUN_BINDING_CONFLICT")
				}
				pluginEntries[key] = entry
			case "resource":
				matched, err := dependencyResourceBindings(selection, dependency)
				if err != nil {
					return contracts.RunBindings{}, err
				}
				if len(matched) == 0 {
					return contracts.RunBindings{}, fmt.Errorf("RUN_BINDING_RESOURCE_NOT_BOUND: %s", dependency.EntryID)
				}
				for _, binding := range matched {
					key := bindingKey(binding)
					resourceBindings[key] = binding
				}
			case "case":
				entry, err := dependencyCaseEntry(selection, dependency)
				if err != nil {
					return contracts.RunBindings{}, err
				}
				caseEntriesByID[workspaceEntryKey(entry.Entry)] = entry.Entry
			default:
				return contracts.RunBindings{}, errors.New("RUN_BINDING_DEPENDENCY_KIND_INVALID")
			}
		}
	}
	var localPluginIDs []string
	if hasLocalCase {
		selectedPluginIDs := map[string]bool{}
		for _, entry := range selection.Entries {
			if entry.Entry.Kind == "plugin" {
				selectedPluginIDs[entry.PluginID] = true
				if entry.Enabled {
					pluginEntries[workspaceEntryKey(entry.Entry)] = entry
				}
			}
		}
		for _, pluginID := range w.Plugins {
			if !selectedPluginIDs[pluginID] {
				localPluginIDs = append(localPluginIDs, pluginID)
			}
		}
		for _, binding := range selection.Bindings {
			resourceBindings[bindingKey(binding)] = binding
		}
	}
	plugins, err := resolveBindingPlugins(manager, pluginEntries, localPluginIDs)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	resourcesBound, err := o.resolveBindingResources(ctx, workspace, app, resourceBindings, resolveBuild)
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
	if dependency.SourceID == "" || dependency.EntryID == "" || dependency.Revision == "" {
		return extensions.WorkspaceEntry{}, errors.New("RUN_BINDING_DEPENDENCY_INVALID")
	}
	for _, entry := range selection.Entries {
		if workspaceEntryKey(entry.Entry) != workspaceEntryKey(dependency) {
			continue
		}
		if !entry.Enabled {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_PLUGIN_DISABLED: %s", dependency.EntryID)
		}
		if dependency.Version != "" && entry.Entry.Version != dependency.Version {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_PLUGIN_VERSION_MISMATCH: %s", dependency.EntryID)
		}
		if entry.Entry.Revision != dependency.Revision {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_PLUGIN_REVISION_MISMATCH: %s", dependency.EntryID)
		}
		return entry, nil
	}
	return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_PLUGIN_NOT_SELECTED: %s", dependency.EntryID)
}

func dependencyCaseEntry(selection extensions.WorkspaceSelection, dependency contracts.CatalogEntryRef) (extensions.WorkspaceEntry, error) {
	if dependency.SourceID == "" || dependency.EntryID == "" || dependency.Revision == "" {
		return extensions.WorkspaceEntry{}, errors.New("RUN_BINDING_DEPENDENCY_INVALID")
	}
	for _, entry := range selection.Entries {
		if workspaceEntryKey(entry.Entry) != workspaceEntryKey(dependency) {
			continue
		}
		if !entry.Enabled {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_CASE_DISABLED: %s", dependency.EntryID)
		}
		if dependency.Version != "" && entry.Entry.Version != dependency.Version {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_CASE_VERSION_MISMATCH: %s", dependency.EntryID)
		}
		if entry.Entry.Revision != dependency.Revision {
			return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_CASE_REVISION_MISMATCH: %s", dependency.EntryID)
		}
		return entry, nil
	}
	return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_CASE_NOT_SELECTED: %s", dependency.EntryID)
}

func dependencyResourceBindings(selection extensions.WorkspaceSelection, dependency contracts.CatalogEntryRef) ([]contracts.ResourceBinding, error) {
	if dependency.SourceID == "" || dependency.EntryID == "" || dependency.Revision == "" {
		return nil, errors.New("RUN_BINDING_DEPENDENCY_INVALID")
	}
	matched := []contracts.ResourceBinding{}
	for _, binding := range selection.Bindings {
		if workspaceEntryKey(binding.EntryRef) != workspaceEntryKey(dependency) {
			continue
		}
		if binding.EntryRef.Revision != dependency.Revision {
			return nil, fmt.Errorf("RUN_BINDING_RESOURCE_REVISION_MISMATCH: %s", dependency.EntryID)
		}
		if dependency.Version != "" && binding.EntryRef.Version != dependency.Version {
			return nil, fmt.Errorf("RUN_BINDING_RESOURCE_VERSION_MISMATCH: %s", dependency.EntryID)
		}
		matched = append(matched, binding)
	}
	return matched, nil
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
		if !found {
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
		current, found := activeByID[pluginID]
		if !found {
			return nil, fmt.Errorf("PLUGIN_BINDING_NOT_ACTIVE: %s@%s", pluginID, entry.Entry.Version)
		}
		if current.Problem != "" {
			return nil, errors.New("PLUGIN_PACKAGE_UNAVAILABLE")
		}
		if !current.Enabled {
			return nil, fmt.Errorf("PLUGIN_BINDING_DISABLED: %s", pluginID)
		}
		if current.Version != entry.Entry.Version {
			return nil, fmt.Errorf("PLUGIN_BINDING_VERSION_NOT_ACTIVE: %s requires %s, active %s", pluginID, entry.Entry.Version, current.Version)
		}
		ref := entry.Entry
		ref.Version = installed.Version
		if ref.DisplayName == "" {
			ref.DisplayName = installed.Name
		}
		result = append(result, ref)
	}
	return result, nil
}

func (o *Orchestrator) resolveBindingResources(ctx context.Context, workspace string, app RunApp, selected map[string]contracts.ResourceBinding, resolveBuild bool) ([]contracts.ResourceBinding, error) {
	if len(selected) == 0 {
		return []contracts.ResourceBinding{}, nil
	}
	if o.Protocol == nil || o.Protocol.Resources == nil {
		return nil, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
	}
	manager := o.Protocol.Resources
	if resolveBuild {
		for _, binding := range selected {
			if binding.VersionPolicy != resources.VersionFollowBuild {
				continue
			}
			_, err := manager.ResolveBuild(ctx, workspace, resources.BuildInput{
				Platform: app.Platform, Source: app.Source, Build: app.Build, Commit: app.Commit,
			}, nil)
			if err != nil {
				return nil, err
			}
			break
		}
	}
	current, err := manager.Bindings(workspace)
	if err != nil {
		return nil, err
	}
	currentByInput := map[string]contracts.ResourceBinding{}
	for _, binding := range current {
		currentByInput[binding.Input] = binding
	}
	inputEntry := map[string]string{}
	result := make([]contracts.ResourceBinding, 0, len(selected))
	for _, binding := range selected {
		if binding.Input == "" || workspaceEntryKey(binding.EntryRef) == "" || binding.VersionPolicy == "" {
			return nil, errors.New("RUN_BINDING_RESOURCE_INVALID")
		}
		key := workspaceEntryKey(binding.EntryRef)
		if previous := inputEntry[binding.Input]; previous != "" && previous != key {
			return nil, errors.New("RUN_BINDING_RESOURCE_INPUT_CONFLICT")
		}
		inputEntry[binding.Input] = key
		actual, found := currentByInput[binding.Input]
		if !found {
			return nil, fmt.Errorf("RESOURCE_MOUNT_NOT_FOUND: %s", binding.Input)
		}
		if workspaceEntryKey(actual.EntryRef) != key || actual.EntryRef.Revision != binding.EntryRef.Revision || actual.VersionPolicy != binding.VersionPolicy {
			return nil, fmt.Errorf("RUN_BINDING_RESOURCE_MISMATCH: %s", binding.Input)
		}
		if actual.ResolvedRevision == "" {
			return nil, fmt.Errorf("RUN_BINDING_RESOURCE_REVISION_MISSING: %s", binding.Input)
		}
		result = append(result, actual)
	}
	return result, nil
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
	selection, err := manager.WorkspaceSelection(ctx, workspace)
	if err != nil {
		return RunReplayBinding{}, err
	}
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
		pluginID := replayPluginID(selection, binding)
		versions, err := manager.Versions(pluginID)
		if err != nil {
			result.Missing = append(result.Missing, "plugin:"+pluginID+"@"+binding.Version)
			continue
		}
		found := false
		active := false
		for _, installed := range versions {
			if installed.Version != binding.Version {
				continue
			}
			found = true
			active = installed.Enabled
			break
		}
		if !found {
			result.Missing = append(result.Missing, "plugin:"+pluginID+"@"+binding.Version)
		} else if !active {
			result.Missing = append(result.Missing, "plugin:"+pluginID+"@"+binding.Version+":not-active")
		}
	}
	if len(bindings.Resources) > 0 && (o.Protocol == nil || o.Protocol.Resources == nil) {
		for _, binding := range bindings.Resources {
			result.Missing = append(result.Missing, "resource:"+binding.EntryRef.SourceID+"@"+binding.ResolvedRevision)
		}
	} else if o.Protocol != nil && o.Protocol.Resources != nil {
		current, err := o.Protocol.Resources.Bindings(workspace)
		if err != nil {
			return RunReplayBinding{}, err
		}
		byInput := map[string]contracts.ResourceBinding{}
		for _, binding := range current {
			byInput[binding.Input] = binding
		}
		for _, binding := range bindings.Resources {
			actual, found := byInput[binding.Input]
			if !found || workspaceEntryKey(actual.EntryRef) != workspaceEntryKey(binding.EntryRef) || actual.EntryRef.Revision != binding.EntryRef.Revision || actual.ResolvedRevision != binding.ResolvedRevision {
				result.Missing = append(result.Missing, "resource:"+binding.EntryRef.SourceID+"@"+binding.ResolvedRevision)
			}
		}
	}
	for _, binding := range bindings.Cases {
		entry, found := selectedEntry(selection, binding)
		if !found || !entry.Enabled || entry.Entry.Revision != binding.Revision || binding.Version != "" && entry.Entry.Version != binding.Version {
			result.Missing = append(result.Missing, "case:"+binding.EntryID+"@"+binding.Revision)
		}
	}
	sort.Strings(result.Missing)
	return result, nil
}

func replayPluginID(selection extensions.WorkspaceSelection, binding contracts.CatalogEntryRef) string {
	for _, entry := range selection.Entries {
		if entry.Entry.Kind == "plugin" && workspaceEntryKey(entry.Entry) == workspaceEntryKey(binding) {
			if entry.PluginID != "" {
				return entry.PluginID
			}
			break
		}
	}
	return binding.EntryID
}

func boundPluginRef(bindings contracts.RunBindings, selection extensions.WorkspaceSelection, pluginID string) (contracts.CatalogEntryRef, bool) {
	for _, binding := range bindings.Plugins {
		if replayPluginID(selection, binding) == pluginID {
			return binding, true
		}
	}
	return contracts.CatalogEntryRef{}, false
}

func boundResourceInput(bindings contracts.RunBindings, pluginID, actionID, inputName string) (contracts.ResourceBinding, bool) {
	reference := pluginID + ":" + actionID + "/" + inputName
	for _, binding := range bindings.Resources {
		if binding.Input == reference {
			return binding, true
		}
	}
	return contracts.ResourceBinding{}, false
}

func selectedEntry(selection extensions.WorkspaceSelection, binding contracts.CatalogEntryRef) (extensions.WorkspaceEntry, bool) {
	for _, entry := range selection.Entries {
		if workspaceEntryKey(entry.Entry) == workspaceEntryKey(binding) {
			return entry, true
		}
	}
	return extensions.WorkspaceEntry{}, false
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
