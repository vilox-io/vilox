package orchestrator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/resources"
)

// caseDependencyWalker expands and validates the exact dependency locks stored
// on workspace case entries. Requested cases are roots; their direct and
// transitive dependencies become the exact run binding set.
type caseDependencyWalker struct {
	manager       extensions.Manager
	root          string
	selection     extensions.WorkspaceSelection
	pluginEntries map[string]extensions.WorkspaceEntry
	pluginKeys    map[string]string
	resources     map[string]contracts.ResourceBinding
	cases         map[string]contracts.CatalogEntryRef
	visiting      map[string]bool
	completed     map[string]contracts.CatalogEntryRef
	installed     map[string]extensions.Installed
	plugins       []contracts.CatalogEntryRef
}

func newCaseDependencyWalker(
	manager extensions.Manager,
	root string,
	selection extensions.WorkspaceSelection,
	pluginEntries map[string]extensions.WorkspaceEntry,
	resourcesByInput map[string]contracts.ResourceBinding,
	cases map[string]contracts.CatalogEntryRef,
) *caseDependencyWalker {
	return &caseDependencyWalker{
		manager:       manager,
		root:          root,
		selection:     selection,
		pluginEntries: pluginEntries,
		pluginKeys:    map[string]string{},
		resources:     resourcesByInput,
		cases:         cases,
		visiting:      map[string]bool{},
		completed:     map[string]contracts.CatalogEntryRef{},
		installed:     map[string]extensions.Installed{},
	}
}

func (walker *caseDependencyWalker) walkCase(manifest casepkg.Manifest, entry extensions.WorkspaceEntry) error {
	if entry.Entry.Kind != "case" || entry.Entry.SourceID == "" || entry.Entry.EntryID == "" || entry.Entry.Revision == "" {
		return errors.New("RUN_BINDING_DEPENDENCY_INVALID")
	}
	if manifest.ID != entry.Entry.EntryID {
		return fmt.Errorf("RUN_BINDING_CASE_MISMATCH: %s", entry.Entry.EntryID)
	}
	key := workspaceEntryKey(entry.Entry)
	if walker.visiting[key] {
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_CYCLE: %s", entry.Entry.EntryID)
	}
	if completed, ok := walker.completed[key]; ok {
		if !sameCatalogEntry(completed, entry.Entry) {
			return fmt.Errorf("RUN_BINDING_CONFLICT: case %s", entry.Entry.EntryID)
		}
		return walker.addCase(entry.Entry)
	}
	walker.visiting[key] = true
	defer delete(walker.visiting, key)

	locked := make(map[string]contracts.CatalogEntryRef, len(entry.Dependencies))
	for _, dependency := range entry.Dependencies {
		if dependency.SourceID == "" || dependency.Kind == "" || dependency.EntryID == "" || dependency.Revision == "" {
			return fmt.Errorf("RUN_BINDING_DEPENDENCY_INVALID: %s", dependency.EntryID)
		}
		switch dependency.Kind {
		case "plugin", "resource", "case":
		default:
			return fmt.Errorf("RUN_BINDING_DEPENDENCY_KIND_INVALID: %s", dependency.Kind)
		}
		if dependency.Kind != "case" && dependency.Version == "" {
			return fmt.Errorf("RUN_BINDING_DEPENDENCY_VERSION_MISSING: %s", dependency.EntryID)
		}
		dependencyKey := workspaceEntryKey(dependency)
		if _, exists := locked[dependencyKey]; exists {
			return fmt.Errorf("RUN_BINDING_DEPENDENCY_LOCK_DUPLICATE: %s", dependency.EntryID)
		}
		locked[dependencyKey] = dependency
	}

	required := make(map[string]bool, len(manifest.Dependencies))
	for _, requirement := range manifest.Dependencies {
		reference := requirement.Reference(entry.Entry.SourceID)
		if reference.Kind == "" || reference.SourceID == "" || reference.EntryID == "" {
			return errors.New("RUN_BINDING_DEPENDENCY_INVALID")
		}
		referenceKey := workspaceEntryKey(reference)
		if required[referenceKey] {
			return fmt.Errorf("RUN_BINDING_DEPENDENCY_DUPLICATE: %s", reference.EntryID)
		}
		required[referenceKey] = true
		dependency, ok := locked[referenceKey]
		if !ok {
			return fmt.Errorf("RUN_BINDING_DEPENDENCY_MISSING: %s", reference.EntryID)
		}
		if err := validateLockedDependency(requirement, reference, dependency); err != nil {
			return err
		}
		if err := walker.bindRequirement(requirement, dependency); err != nil {
			return err
		}
	}
	for dependencyKey, dependency := range locked {
		if !required[dependencyKey] {
			return fmt.Errorf("RUN_BINDING_DEPENDENCY_LOCK_STALE: %s", dependency.EntryID)
		}
	}
	if err := walker.addCase(entry.Entry); err != nil {
		return err
	}
	walker.completed[key] = entry.Entry
	return nil
}

// A local package has no catalog lock. Its external dependencies must
// resolve uniquely in the workspace and satisfy the same requirements as
// installed packages. A local sibling may only satisfy an unpinned case.
func (walker *caseDependencyWalker) walkLocalCase(manifest casepkg.Manifest) error {
	installed, err := casepkg.IsInstalled(walker.root, manifest.ID)
	if err != nil {
		return err
	}
	if installed {
		return fmt.Errorf("CASE_BINDING_NOT_SELECTED: %s", manifest.ID)
	}
	if walker.visiting[manifest.ID] {
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_CYCLE: %s", manifest.ID)
	}
	walker.visiting[manifest.ID] = true
	defer delete(walker.visiting, manifest.ID)
	for _, requirement := range manifest.Dependencies {
		var selected contracts.CatalogEntryRef
		for _, candidate := range walker.selection.Entries {
			ref := candidate.Entry
			if ref.Kind != requirement.Kind || ref.EntryID != requirement.ID ||
				requirement.SourceID != "" && ref.SourceID != requirement.SourceID {
				continue
			}
			if selected.EntryID != "" {
				return fmt.Errorf("RUN_BINDING_DEPENDENCY_AMBIGUOUS: %s", requirement.ID)
			}
			selected = ref
		}
		if selected.EntryID == "" {
			if requirement.Kind != "case" || requirement.SourceID != "" || requirement.Revision != "" || requirement.Version != "" {
				return fmt.Errorf("RUN_BINDING_DEPENDENCY_MISSING: %s", requirement.ID)
			}
			sibling, err := walker.loadCaseManifest(requirement.ID)
			if err != nil {
				return err
			}
			if err := walker.walkLocalCase(sibling); err != nil {
				return err
			}
			continue
		}
		if err := validateLockedDependency(requirement, requirement.Reference(selected.SourceID), selected); err != nil {
			return err
		}
		if err := walker.bindRequirement(requirement, selected); err != nil {
			return err
		}
	}
	return nil
}

func (walker *caseDependencyWalker) bindRequirement(requirement casepkg.Dependency, dependency contracts.CatalogEntryRef) error {
	switch dependency.Kind {
	case "plugin":
		plugin, err := dependencyPluginEntry(walker.selection, dependency)
		if err != nil {
			return err
		}
		if err := walker.addPlugin(plugin, true); err != nil {
			return err
		}
		return walker.requirePluginActions(plugin, requirement.Actions)
	case "resource":
		return walker.addResourceRequirement(requirement, dependency)
	case "case":
		nested, err := dependencyCaseEntry(walker.selection, dependency)
		if err != nil {
			return err
		}
		nestedManifest, err := walker.loadCaseManifest(nested.Entry.EntryID)
		if err != nil {
			return err
		}
		return walker.walkCase(nestedManifest, nested)
	default:
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_KIND_INVALID: %s", dependency.Kind)
	}
}

func validateLockedDependency(requirement casepkg.Dependency, expected, locked contracts.CatalogEntryRef) error {
	switch requirement.Kind {
	case "plugin", "resource", "case":
	default:
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_KIND_INVALID: %s", requirement.Kind)
	}
	if locked.SourceID != expected.SourceID || locked.Kind != expected.Kind || locked.EntryID != expected.EntryID || locked.Revision == "" {
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_INVALID: %s", expected.EntryID)
	}
	if requirement.Revision != "" && locked.Revision != requirement.Revision {
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_REVISION_MISMATCH: %s", locked.EntryID)
	}
	if expected.Revision != "" && locked.Revision != expected.Revision {
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_REVISION_MISMATCH: %s", locked.EntryID)
	}
	if expected.Version != "" && locked.Version != expected.Version {
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_VERSION_MISMATCH: %s", locked.EntryID)
	}
	if requirement.Version != "" && !requirement.Accepts(locked.Version) {
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_VERSION_MISMATCH: %s", locked.EntryID)
	}
	if locked.Kind != "case" && locked.Version == "" {
		return fmt.Errorf("RUN_BINDING_DEPENDENCY_VERSION_MISSING: %s", locked.EntryID)
	}
	return nil
}

func (walker *caseDependencyWalker) loadCaseManifest(caseID string) (casepkg.Manifest, error) {
	if caseID == "" || caseID == "." || caseID == ".." || filepath.Base(caseID) != caseID || strings.ContainsAny(caseID, `/\`) {
		return casepkg.Manifest{}, errors.New("RUN_BINDING_DEPENDENCY_INVALID")
	}
	manifest, err := casepkg.LoadManifest(filepath.Join(walker.root, "cases", caseID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return casepkg.Manifest{}, fmt.Errorf("RUN_BINDING_CASE_MANIFEST_MISSING: %s", caseID)
		}
		return casepkg.Manifest{}, fmt.Errorf("RUN_BINDING_CASE_MANIFEST_INVALID: %s: %w", caseID, err)
	}
	if manifest.ID != caseID {
		return casepkg.Manifest{}, fmt.Errorf("RUN_BINDING_CASE_MANIFEST_MISMATCH: %s", caseID)
	}
	return manifest, nil
}

func (walker *caseDependencyWalker) addPlugin(entry extensions.WorkspaceEntry, explicit bool) error {
	if entry.Entry.Kind != "plugin" || entry.Entry.SourceID == "" || entry.Entry.EntryID == "" || entry.Entry.Revision == "" {
		return errors.New("RUN_BINDING_DEPENDENCY_INVALID")
	}
	pluginID := entry.PluginID
	if pluginID == "" {
		pluginID = entry.Entry.EntryID
	}
	if pluginID == "" || entry.Entry.Version == "" {
		return fmt.Errorf("RUN_BINDING_PLUGIN_VERSION_REQUIRED: %s", entry.Entry.EntryID)
	}
	key := workspaceEntryKey(entry.Entry)
	if previousKey, exists := walker.pluginKeys[pluginID]; exists && previousKey != key {
		return fmt.Errorf("RUN_BINDING_CONFLICT: plugin %s", pluginID)
	}
	if previous, exists := walker.pluginEntries[key]; exists {
		if previous.PluginID != entry.PluginID || !sameCatalogEntry(previous.Entry, entry.Entry) {
			return fmt.Errorf("RUN_BINDING_CONFLICT: plugin %s", pluginID)
		}
		return nil
	}
	ref := entry.Entry
	// Package dependencies are traversed first. Loose scripts can call
	// any enabled action, so freeze the remaining immutable identities
	// without opening unrelated packages. Usage always verifies the bytes.
	if explicit || ref.PackageDigest == "" {
		runtime := walker.manager.Executor()
		runtime.ExpectedPackageDigest = ref.PackageDigest
		installed, err := runtime.VerifiedVersion(pluginID, ref.Version)
		if err != nil {
			return fmt.Errorf("%w: %s@%s", err, pluginID, ref.Version)
		}
		ref.PackageDigest = installed.PackageDigest
		if ref.DisplayName == "" {
			ref.DisplayName = installed.Name
		}
		walker.installed[pluginID] = installed
	}
	walker.plugins = append(walker.plugins, ref)
	walker.pluginEntries[key] = entry
	walker.pluginKeys[pluginID] = key
	return nil
}

func (walker *caseDependencyWalker) requirePluginActions(entry extensions.WorkspaceEntry, actions []string) error {
	pluginID := entry.PluginID
	if pluginID == "" {
		pluginID = entry.Entry.EntryID
	}
	installed := walker.installed[pluginID]
	available := make(map[string]extensions.Action, len(installed.Actions))
	for _, action := range installed.Actions {
		available[action.ID] = action
	}
	// An unrestricted dependency can call any action. Freeze its mounted
	// inputs, but only require an unbound input when that action is called.
	if len(actions) == 0 {
		for _, action := range installed.Actions {
			actions = append(actions, action.ID)
		}
	}
	for _, actionID := range actions {
		action, found := available[actionID]
		if !found {
			return fmt.Errorf("RUN_BINDING_PLUGIN_ACTION_MISSING: %s@%s: %s", pluginID, installed.Version, actionID)
		}
		bindings, err := actionResourceBindings(walker.selection, pluginID, action)
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			if err := walker.mergeResource(binding); err != nil {
				return err
			}
		}
	}
	return nil
}

func (walker *caseDependencyWalker) addResourceRequirement(requirement casepkg.Dependency, locked contracts.CatalogEntryRef) error {
	alias := requirement.As
	if alias == "" {
		alias = requirement.ID
	}
	if alias == "" {
		return errors.New("RUN_BINDING_RESOURCE_INVALID")
	}
	entry, err := dependencyResourceEntry(walker.selection, locked)
	if err != nil {
		return err
	}
	var matched *contracts.ResourceBinding
	for index := range walker.selection.Bindings {
		binding := walker.selection.Bindings[index]
		if binding.Input != alias {
			continue
		}
		if matched != nil {
			return fmt.Errorf("RUN_BINDING_RESOURCE_INPUT_CONFLICT: %s", alias)
		}
		copy := binding
		matched = &copy
	}
	if matched == nil {
		return fmt.Errorf("RUN_BINDING_RESOURCE_NOT_BOUND: %s", alias)
	}
	binding := *matched
	if err := validateResourceBindingForEntry(alias, binding, entry.Entry); err != nil {
		return err
	}
	if requirement.Policy != "" && binding.VersionPolicy != requirement.Policy {
		return fmt.Errorf("RUN_BINDING_RESOURCE_POLICY_MISMATCH: %s", alias)
	}
	if !validRunResourcePolicy(binding.VersionPolicy) {
		return fmt.Errorf("RUN_BINDING_RESOURCE_POLICY_INVALID: %s", alias)
	}
	return walker.mergeResource(binding)
}

func dependencyResourceEntry(selection extensions.WorkspaceSelection, dependency contracts.CatalogEntryRef) (extensions.WorkspaceEntry, error) {
	if dependency.Kind != "resource" || dependency.SourceID == "" || dependency.EntryID == "" || dependency.Revision == "" || dependency.Version == "" {
		return extensions.WorkspaceEntry{}, errors.New("RUN_BINDING_DEPENDENCY_INVALID")
	}
	var matched *extensions.WorkspaceEntry
	for index := range selection.Entries {
		entry := selection.Entries[index]
		if workspaceEntryKey(entry.Entry) != workspaceEntryKey(dependency) {
			continue
		}
		if matched != nil {
			return extensions.WorkspaceEntry{}, errors.New("RUN_BINDING_CONFLICT")
		}
		copy := entry
		matched = &copy
	}
	if matched == nil {
		return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_RESOURCE_NOT_SELECTED: %s", dependency.EntryID)
	}
	entry := *matched
	if !entry.Enabled {
		return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_RESOURCE_DISABLED: %s", dependency.EntryID)
	}
	if entry.Entry.Version != dependency.Version {
		return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_RESOURCE_VERSION_MISMATCH: %s", dependency.EntryID)
	}
	if entry.Entry.Revision != dependency.Revision {
		return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_RESOURCE_REVISION_MISMATCH: %s", dependency.EntryID)
	}
	if dependency.PackageDigest != "" && entry.Entry.PackageDigest != dependency.PackageDigest {
		return extensions.WorkspaceEntry{}, fmt.Errorf("RUN_BINDING_RESOURCE_DIGEST_MISMATCH: %s", dependency.EntryID)
	}
	return entry, nil
}

func validateResourceBindingForEntry(alias string, binding contracts.ResourceBinding, entry contracts.CatalogEntryRef) error {
	if binding.Input == "" || binding.EntryRef.Kind != "resource" {
		return fmt.Errorf("RUN_BINDING_RESOURCE_INVALID: %s", alias)
	}
	if workspaceEntryKey(binding.EntryRef) != workspaceEntryKey(entry) {
		return fmt.Errorf("RUN_BINDING_RESOURCE_MISMATCH: %s", alias)
	}
	if binding.EntryRef.Revision != entry.Revision {
		return fmt.Errorf("RUN_BINDING_RESOURCE_REVISION_MISMATCH: %s", alias)
	}
	if binding.EntryRef.Version != entry.Version {
		return fmt.Errorf("RUN_BINDING_RESOURCE_VERSION_MISMATCH: %s", alias)
	}
	if binding.EntryRef.PackageDigest != entry.PackageDigest {
		return fmt.Errorf("RUN_BINDING_RESOURCE_DIGEST_MISMATCH: %s", alias)
	}
	return nil
}

func (walker *caseDependencyWalker) mergeResource(binding contracts.ResourceBinding) error {
	if binding.Input == "" {
		return errors.New("RUN_BINDING_RESOURCE_INVALID")
	}
	if previous, exists := walker.resources[binding.Input]; exists {
		if !sameResourceBinding(previous, binding) {
			return fmt.Errorf("RUN_BINDING_RESOURCE_INPUT_CONFLICT: %s", binding.Input)
		}
		return nil
	}
	walker.resources[binding.Input] = binding
	return nil
}

func (walker *caseDependencyWalker) addLocalCaseWorkspace() error {
	for _, entry := range walker.selection.Entries {
		if entry.Entry.Kind == "plugin" && entry.Enabled && !entry.CapabilityOnly {
			if err := walker.addPlugin(entry, false); err != nil {
				return err
			}
		}
	}
	for _, binding := range walker.selection.Bindings {
		if binding.Input == "" || binding.EntryRef.Kind != "resource" || !validRunResourcePolicy(binding.VersionPolicy) {
			return fmt.Errorf("RUN_BINDING_RESOURCE_INVALID: %s", binding.Input)
		}
		entry, err := dependencyResourceEntry(walker.selection, binding.EntryRef)
		if err != nil {
			return err
		}
		if err := validateResourceBindingForEntry(binding.Input, binding, entry.Entry); err != nil {
			return err
		}
		if err := walker.mergeResource(binding); err != nil {
			return err
		}
	}
	return nil
}

func (walker *caseDependencyWalker) addCase(entry contracts.CatalogEntryRef) error {
	key := workspaceEntryKey(entry)
	if previous, exists := walker.cases[key]; exists {
		if !sameCatalogEntry(previous, entry) {
			return fmt.Errorf("RUN_BINDING_CONFLICT: case %s", entry.EntryID)
		}
		return nil
	}
	walker.cases[key] = entry
	return nil
}

func sameCatalogEntry(left, right contracts.CatalogEntryRef) bool {
	return left.SourceID == right.SourceID &&
		left.Kind == right.Kind &&
		left.EntryID == right.EntryID &&
		left.Revision == right.Revision &&
		left.Version == right.Version &&
		left.PackageDigest == right.PackageDigest
}

func sameResourceBinding(left, right contracts.ResourceBinding) bool {
	return left.Input == right.Input &&
		left.EntryRef.SourceID == right.EntryRef.SourceID &&
		left.EntryRef.Kind == right.EntryRef.Kind &&
		left.EntryRef.EntryID == right.EntryRef.EntryID &&
		left.EntryRef.Revision == right.EntryRef.Revision &&
		left.EntryRef.Version == right.EntryRef.Version &&
		left.EntryRef.PackageDigest == right.EntryRef.PackageDigest &&
		left.VersionPolicy == right.VersionPolicy &&
		left.ResolvedRevision == right.ResolvedRevision
}

func validRunResourcePolicy(policy string) bool {
	switch policy {
	case resources.VersionFixed, resources.VersionTrackBranch, resources.VersionFollowBuild:
		return true
	default:
		return false
	}
}
