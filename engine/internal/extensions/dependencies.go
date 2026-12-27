package extensions

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/resources"
)

// ResolveDependencies expands explicit targets from a single catalog snapshot.
// The resulting package list carries the exact edges selected for each case.
func (m Manager) ResolveDependencies(ctx context.Context, workspaceID string, readSource func(string) (Catalog, error), request *contracts.CatalogPlan, applying bool) (WorkspaceCatalogInput, error) {
	workspace, revision, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return WorkspaceCatalogInput{}, err
	}
	// Preserve the exact workspace revision used for dependency resolution.
	// The final store write rejects concurrent changes to that selection.
	resolver := dependencyResolver{
		workspace:  workspace,
		manager:    m,
		bindings:   selection.Bindings,
		readSource: readSource,
		catalog:    make(map[string]map[string]CatalogEntry),
		installed:  make(map[string]WorkspaceEntry),
		targets:    make(map[string]contracts.CatalogPlanItem),
		visiting:   make(map[string]bool),
		resolved:   make(map[string]contracts.CatalogEntryRef),
		request:    request,
		applying:   applying,
	}
	for _, e := range selection.Entries {
		if e.Enabled {
			resolver.installed[workspaceEntryKey(e.Entry)] = e
		}
	}
	for _, item := range request.Items {
		if item.Action == "publish" {
			continue
		}
		key := workspaceEntryKey(item.Entry)
		if _, exists := resolver.targets[key]; exists {
			return WorkspaceCatalogInput{}, errors.New("CATALOG_PLAN_DUPLICATE_ENTRY")
		}
		resolver.targets[key] = item
	}
	// A compatible update to a selected dependency also changes the case lock.
	// Include affected cases in the review instead of silently changing them on apply.
	for index := 0; index < len(request.Items); index++ {
		item := request.Items[index]
		if item.Action == "publish" {
			continue
		}
		if item.Action != "remove" {
			if _, err := resolver.resolve(item.Entry); err != nil {
				return WorkspaceCatalogInput{}, err
			}
		}
		for _, existing := range selection.Entries {
			if !existing.Enabled || existing.Entry.Kind != "case" {
				continue
			}
			key := workspaceEntryKey(existing.Entry)
			if _, changing := resolver.targets[key]; changing {
				continue
			}
			for _, dep := range existing.Dependencies {
				if workspaceEntryKey(dep) != workspaceEntryKey(item.Entry) {
					continue
				}
				if item.Action == "remove" {
					conflict := planConflict("CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE",
						fmt.Sprintf("用例包「%s」仍在使用「%s」，请先更新或移除该用例包。", existing.Entry.EntryID, dep.EntryID),
						[]contracts.CatalogEntryRef{existing.Entry, dep})
					request.Items[index].Conflicts = append(request.Items[index].Conflicts, conflict)
					continue
				}
				if item.Entry.Revision == dep.Revision {
					continue
				}
				candidate, found, err := resolver.lookup(existing.Entry)
				if err != nil {
					return WorkspaceCatalogInput{}, err
				}
				if applying || !found || candidate.Revision != existing.Entry.Revision {
					return WorkspaceCatalogInput{}, fmt.Errorf("CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE: %s requires %s", existing.Entry.EntryID, dep.EntryID)
				}
				refresh := contracts.CatalogPlanItem{Entry: existing.Entry, Action: "mount"}
				request.Items = append(request.Items, refresh)
				resolver.targets[key] = refresh
				break
			}
		}
	}
	if err := resolver.resolveBindings(); err != nil {
		return WorkspaceCatalogInput{}, err
	}
	mounts, err := resolver.previewBindings(ctx)
	if err != nil {
		return WorkspaceCatalogInput{}, err
	}
	packages, err := prepareWorkspacePackages(ctx, m, resolver.packages)
	if err != nil {
		return WorkspaceCatalogInput{}, err
	}
	workspace.AppID = resolver.workspace.AppID
	return WorkspaceCatalogInput{workspace: workspace, revision: revision, selection: selection, Packages: packages, mounts: mounts}, nil
}

type dependencyResolver struct {
	workspace  contracts.Workspace
	manager    Manager
	bindings   []contracts.ResourceBinding
	readSource func(string) (Catalog, error)
	catalog    map[string]map[string]CatalogEntry
	installed  map[string]WorkspaceEntry
	targets    map[string]contracts.CatalogPlanItem
	visiting   map[string]bool
	resolved   map[string]contracts.CatalogEntryRef
	request    *contracts.CatalogPlan
	applying   bool
	packages   []WorkspaceCatalogPackage
}

func entryReference(e CatalogEntry) contracts.CatalogEntryRef {
	return contracts.CatalogEntryRef{SourceID: e.SourceID, Kind: e.Kind, EntryID: e.EntryID, Revision: e.Revision, Version: e.Version, DisplayName: e.Name}
}

// Load each repository once, including explicitly named cross-source
// dependencies and dependent cases that need a new lock.
func (r *dependencyResolver) lookup(ref contracts.CatalogEntryRef) (CatalogEntry, bool, error) {
	entries, loaded := r.catalog[ref.SourceID]
	if !loaded {
		catalog, err := r.readSource(ref.SourceID)
		if err != nil {
			return CatalogEntry{}, false, err
		}
		entries = make(map[string]CatalogEntry, len(catalog.Entries))
		for _, entry := range catalog.Entries {
			entries[workspaceEntryKey(entryReference(entry))] = entry
		}
		r.catalog[ref.SourceID] = entries
	}
	entry, found := entries[workspaceEntryKey(ref)]
	return entry, found, nil
}

func (r *dependencyResolver) resolve(ref contracts.CatalogEntryRef) (contracts.CatalogEntryRef, error) {
	key := workspaceEntryKey(ref)
	if r.visiting[key] {
		return ref, fmt.Errorf("CATALOG_DEPENDENCY_CYCLE: %s", ref.EntryID)
	}
	if selected, ok := r.resolved[key]; ok {
		return selected, nil
	}
	entry, ok, err := r.lookup(ref)
	if err != nil {
		return ref, err
	}
	if !ok {
		return ref, fmt.Errorf("CATALOG_ENTRY_MISSING: %s/%s/%s", ref.SourceID, ref.Kind, ref.EntryID)
	}
	if ref.Revision != entry.Revision {
		return ref, fmt.Errorf("CATALOG_PLAN_STALE: %s", ref.EntryID)
	}
	if !entry.MatchesApplication(r.workspace) {
		return ref, fmt.Errorf("CATALOG_CASE_APP_MISMATCH: %s requires %s", entry.EntryID, entry.CaseAppID)
	}
	if entry.Kind == "case" && r.workspace.AppID == "" && entry.matchesPrimaryApp("", r.workspace.Apps) {
		r.workspace.AppID = entry.CaseAppID
	}
	ref = entryReference(entry)
	r.visiting[key] = true
	defer delete(r.visiting, key)
	pkg := WorkspaceCatalogPackage{Entry: ref, Version: entry.Version, Digest: entry.Revision}
	if entry.Kind == "plugin" {
		pkg.PluginID = entry.EntryID
		pkg.Digest = entry.PluginDigest()
		if pkg.Digest == "" {
			return ref, errors.New("CATALOG_PACKAGE_DIGEST_MISMATCH")
		}
	}
	if entry.Kind != "resource" {
		pkg.Source = entry.PackageRoot
	}
	for _, requirement := range entry.Requirements {
		dep, err := r.require(requirement, entry.SourceID)
		if err != nil {
			return ref, fmt.Errorf("%w (required by %s)", err, entry.EntryID)
		}
		pkg.Dependencies = append(pkg.Dependencies, dep)
	}
	r.packages = append(r.packages, pkg)
	r.resolved[key] = ref
	return ref, nil
}

func (r *dependencyResolver) require(d casepkg.Dependency, parent string) (contracts.CatalogEntryRef, error) {
	ref := d.Reference(parent)
	key := workspaceEntryKey(ref)
	if d.Kind == "resource" && d.As == "" {
		d.As = d.ID
	}
	target, planned := r.targets[key]
	current, installed := r.installed[key]
	if planned && target.Action == "remove" {
		return ref, fmt.Errorf("CATALOG_DEPENDENCY_REMOVED: %s", ref.EntryID)
	}
	if !planned && installed && d.Accepts(current.Entry.Version) && (ref.Revision == "" || current.Entry.Revision == ref.Revision) {
		switch ref.Kind {
		case "plugin":
			plugin, found, err := r.manager.selectedInstalled(current.PluginID, current.Entry.Version)
			if err != nil {
				return ref, err
			}
			if found && supportsActions(plugin.Manifest, d.Actions) {
				return current.Entry, nil
			}
		case "resource":
			for _, binding := range r.bindings {
				if binding.Input == d.As && (d.Policy == "" || binding.VersionPolicy == d.Policy) && workspaceCatalogPackageKey(binding.EntryRef) == workspaceCatalogPackageKey(current.Entry) {
					return current.Entry, nil
				}
			}
		case "case":
			return current.Entry, nil
		}
	}
	if !planned {
		if r.applying {
			return ref, fmt.Errorf("CATALOG_PLAN_INCOMPLETE: %s", ref.EntryID)
		}
		entry, exists, err := r.lookup(ref)
		if err != nil {
			return ref, err
		}
		if !exists {
			return ref, fmt.Errorf("CATALOG_DEPENDENCY_MISSING: %s/%s", ref.SourceID, ref.EntryID)
		}
		target = contracts.CatalogPlanItem{Entry: entryReference(entry), Action: "install"}
		if installed {
			target.Action = "upgrade"
		}
		r.request.Items = append(r.request.Items, target)
		r.targets[key] = target
	}
	actual, err := r.resolve(target.Entry)
	if err != nil {
		return ref, err
	}
	if !d.Accepts(actual.Version) || ref.Revision != "" && ref.Revision != actual.Revision {
		return ref, fmt.Errorf("CATALOG_DEPENDENCY_VERSION_CONFLICT: %s requires %s, selected %s", ref.EntryID, d.Version, actual.Version)
	}
	if len(d.Actions) > 0 {
		manifest, err := ReadSourceManifest(r.catalog[ref.SourceID][key].PackageRoot)
		if err != nil {
			return ref, err
		}
		if !supportsActions(manifest, d.Actions) {
			return ref, fmt.Errorf("CATALOG_ACTION_MISSING: %s requires %v", ref.EntryID, d.Actions)
		}
	}
	if ref.Kind == "resource" {
		if err := r.bind(d, actual); err != nil {
			return ref, err
		}
	}
	return actual, nil
}

// Carry every input forward on a resource upgrade, including inputs that
// were mounted directly and have no case to request them again.
func (r *dependencyResolver) resolveBindings() error {
	byInput := make(map[string]contracts.ResourceBinding)
	for _, binding := range r.request.Bindings {
		if _, duplicate := byInput[binding.Input]; duplicate {
			return fmt.Errorf("CATALOG_BINDING_CONFLICT: %s", binding.Input)
		}
		byInput[binding.Input] = binding
	}
	for _, old := range r.bindings {
		key := workspaceEntryKey(old.EntryRef)
		target, changing := r.targets[key]
		if changing && target.Action == "remove" {
			continue
		}
		if next, supplied := byInput[old.Input]; supplied {
			if workspaceEntryKey(next.EntryRef) != key {
				return fmt.Errorf("CATALOG_BINDING_CONFLICT: %s already belongs to %s", old.Input, old.EntryRef.EntryID)
			}
			continue
		}
		if !changing || old.EntryRef.Revision == target.Entry.Revision {
			continue
		}
		if r.applying {
			return fmt.Errorf("CATALOG_BINDING_MISSING: %s", old.Input)
		}
		old.EntryRef = target.Entry
		r.request.Bindings = append(r.request.Bindings, old)
	}
	return nil
}

func (r *dependencyResolver) bind(d casepkg.Dependency, ref contracts.CatalogEntryRef) error {
	for i, binding := range r.request.Bindings {
		if binding.Input != d.As {
			continue
		}
		if workspaceCatalogPackageKey(binding.EntryRef) != workspaceCatalogPackageKey(ref) {
			return fmt.Errorf("CATALOG_BINDING_CONFLICT: %s", d.As)
		}
		if binding.VersionPolicy == "" {
			r.request.Bindings[i].VersionPolicy = d.Policy
		}
		return nil
	}
	if r.applying {
		return fmt.Errorf("CATALOG_BINDING_MISSING: %s", d.As)
	}
	binding := contracts.ResourceBinding{Input: d.As, EntryRef: ref, VersionPolicy: d.Policy}
	for _, old := range r.bindings {
		if old.Input == d.As && workspaceEntryKey(old.EntryRef) == workspaceEntryKey(ref) &&
			(d.Policy == "" || d.Policy == old.VersionPolicy) {
			binding.VersionPolicy = old.VersionPolicy
			binding.ResolvedRevision = old.ResolvedRevision
			break
		}
	}
	r.request.Bindings = append(r.request.Bindings, binding)
	return nil
}

// Policy applies to an input, not to a catalog revision. Check the effective
// policy (including inline fixed content) before any Git resolution or writes.
func (r *dependencyResolver) previewBindings(ctx context.Context) (map[string]resources.Mount, error) {
	if len(r.request.Bindings) == 0 {
		return nil, nil
	}
	if r.manager.Resources == nil {
		return nil, errors.New("RESOURCE_MANAGER_UNAVAILABLE")
	}
	mounts := make(map[string]resources.Mount, len(r.request.Bindings))
	for i, binding := range r.request.Bindings {
		mount, err := r.manager.Resources.PreviewMount(ctx, r.workspace.WorkspaceID, binding)
		if err != nil {
			return nil, err
		}
		mounts[binding.Input] = mount
		r.request.Bindings[i] = mount.Binding
	}
	for _, pkg := range r.packages {
		if pkg.Entry.Kind == "case" {
			entry := r.catalog[pkg.Entry.SourceID][workspaceEntryKey(pkg.Entry)]
			if err := checkResourcePolicies(pkg.Entry, entry.Requirements, mounts); err != nil {
				return nil, err
			}
		}
	}
	changed := make(map[string]bool)
	for _, old := range r.bindings {
		if next, ok := mounts[old.Input]; ok && old.VersionPolicy != next.Binding.VersionPolicy {
			changed[workspaceEntryKey(old.EntryRef)] = true
		}
	}
	for key, current := range r.installed {
		if current.Entry.Kind != "case" || !slices.ContainsFunc(current.Dependencies, func(dep contracts.CatalogEntryRef) bool {
			return changed[workspaceEntryKey(dep)]
		}) {
			continue
		}
		if target, planned := r.targets[key]; planned && (target.Action == "remove" || target.Entry.Revision != current.Entry.Revision) {
			continue
		}
		// Unchanged cases run their installed manifest, even after source removal.
		id := current.Entry.EntryID
		if !filepath.IsLocal(id) || filepath.Base(id) != id || id == "." {
			return nil, errors.New("CASE_ID_INVALID")
		}
		manifest, err := casepkg.LoadManifest(filepath.Join(r.workspace.Root, "cases", id))
		if err != nil {
			return nil, err
		}
		if manifest.ID != id {
			return nil, fmt.Errorf("CATALOG_CASE_ID_MISMATCH: %s", id)
		}
		if err := checkResourcePolicies(current.Entry, manifest.Dependencies, mounts); err != nil {
			return nil, err
		}
	}
	return mounts, nil
}

func checkResourcePolicies(entry contracts.CatalogEntryRef, requirements []casepkg.Dependency, mounts map[string]resources.Mount) error {
	for _, d := range requirements {
		if d.Kind != "resource" {
			continue
		}
		alias := d.As
		if alias == "" {
			alias = d.ID
		}
		mount, changed := mounts[alias]
		if !changed {
			continue
		}
		binding := mount.Binding
		if workspaceEntryKey(binding.EntryRef) != workspaceEntryKey(d.Reference(entry.SourceID)) ||
			d.Policy != "" && d.Policy != binding.VersionPolicy {
			return fmt.Errorf("CATALOG_BINDING_CONFLICT: %s requires %s (%s)", entry.EntryID, alias, d.Policy)
		}
	}
	return nil
}

func supportsActions(manifest Manifest, ids []string) bool {
	for _, id := range ids {
		if !slices.ContainsFunc(manifest.Actions, func(a Action) bool { return a.ID == id }) {
			return false
		}
	}
	return true
}
