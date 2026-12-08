package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/casepkg"
	corestore "github.com/vilox-io/vilox/engine/internal/store"
)

const workspaceSelectionPolicyKey = "extensionSelection"

type WorkspaceEntry struct {
	Entry           contracts.CatalogEntryRef `json:"entry"`
	PluginID        string                    `json:"pluginId,omitempty"`
	Enabled         bool                      `json:"enabled"`
	InstallBaseline string                    `json:"installBaseline,omitempty"`
}

type WorkspaceSelection struct {
	WorkspaceID string                      `json:"workspaceId"`
	Entries     []WorkspaceEntry            `json:"entries"`
	Bindings    []contracts.ResourceBinding `json:"bindings"`
}

type WorkspaceCatalogPackage struct {
	Entry              contracts.CatalogEntryRef `json:"entry"`
	PluginID           string                    `json:"pluginId,omitempty"`
	Version            string                    `json:"version,omitempty"`
	Source             string                    `json:"source,omitempty"`
	Digest             string                    `json:"digest,omitempty"`
	MissingPermissions []string                  `json:"missingPermissions,omitempty"`
}

type WorkspacePluginRequirement struct {
	PluginID string                    `json:"pluginId"`
	Version  string                    `json:"version"`
	Entry    contracts.CatalogEntryRef `json:"entry"`
}

type WorkspaceCatalogInput struct {
	Packages     []WorkspaceCatalogPackage    `json:"packages"`
	Requirements []WorkspacePluginRequirement `json:"requirements"`
}

func (m Manager) loadWorkspace(ctx context.Context, workspaceID string) (contracts.Workspace, int64, WorkspaceSelection, error) {
	if m.WorkspaceStore == nil {
		return contracts.Workspace{}, 0, WorkspaceSelection{}, errors.New("WORKSPACE_STORE_REQUIRED")
	}
	if workspaceID == "" || workspaceID != strings.TrimSpace(workspaceID) {
		return contracts.Workspace{}, 0, WorkspaceSelection{}, errors.New("WORKSPACE_ID_INVALID")
	}
	var workspace contracts.Workspace
	revision, err := m.WorkspaceStore.GetInWorkspace(ctx, "workspace", workspaceID, workspaceID, &workspace)
	selection := WorkspaceSelection{WorkspaceID: workspaceID, Entries: []WorkspaceEntry{}, Bindings: []contracts.ResourceBinding{}}
	if errors.Is(err, corestore.ErrNotFound) {
		return contracts.Workspace{}, 0, WorkspaceSelection{}, errors.New("WORKSPACE_NOT_FOUND")
	}
	if err != nil {
		return contracts.Workspace{}, 0, WorkspaceSelection{}, err
	}
	raw, exists := workspace.Policy[workspaceSelectionPolicyKey]
	if exists {
		body, err := json.Marshal(raw)
		if err != nil {
			return contracts.Workspace{}, 0, WorkspaceSelection{}, err
		}
		if err = json.Unmarshal(body, &selection); err != nil {
			return contracts.Workspace{}, 0, WorkspaceSelection{}, fmt.Errorf("WORKSPACE_SELECTION_INVALID: %w", err)
		}
	}
	if selection.WorkspaceID != workspaceID {
		return contracts.Workspace{}, 0, WorkspaceSelection{}, errors.New("WORKSPACE_SELECTION_INVALID")
	}
	if err = validateWorkspaceSelection(selection); err != nil {
		return contracts.Workspace{}, 0, WorkspaceSelection{}, err
	}
	return workspace, revision, selection, nil
}

func (m Manager) saveWorkspaceSelection(ctx context.Context, workspace contracts.Workspace, revision int64, selection WorkspaceSelection) error {
	if err := validateWorkspaceSelection(selection); err != nil {
		return err
	}
	body, err := json.Marshal(selection)
	if err != nil {
		return err
	}
	var value any
	if err = json.Unmarshal(body, &value); err != nil {
		return err
	}
	policy := make(map[string]any, len(workspace.Policy)+1)
	for key, existing := range workspace.Policy {
		policy[key] = existing
	}
	policy[workspaceSelectionPolicyKey] = value
	workspace.Policy = policy
	err = m.WorkspaceStore.Batch(ctx, []corestore.Doc{{
		Kind:      "workspace",
		ID:        workspace.WorkspaceID,
		Workspace: workspace.WorkspaceID,
		Value:     workspace,
		Expected:  &revision,
	}}, "workspace.extensions.updated", workspace.WorkspaceID, nil)
	if errors.Is(err, corestore.ErrConflict) {
		return errors.New("WORKSPACE_SELECTION_CONFLICT")
	}
	return err
}

func validateWorkspaceSelection(selection WorkspaceSelection) error {
	if selection.WorkspaceID == "" || selection.WorkspaceID != strings.TrimSpace(selection.WorkspaceID) {
		return errors.New("WORKSPACE_ID_INVALID")
	}
	seen := map[string]bool{}
	plugins := map[string]bool{}
	for _, entry := range selection.Entries {
		if err := validateCatalogEntryRef(entry.Entry); err != nil {
			return err
		}
		key := workspaceEntryKey(entry.Entry)
		if seen[key] {
			return errors.New("WORKSPACE_SELECTION_DUPLICATE_ENTRY")
		}
		seen[key] = true
		if entry.Entry.Kind == "plugin" && entry.PluginID == "" {
			return errors.New("WORKSPACE_SELECTION_PLUGIN_ID_REQUIRED")
		}
		if entry.Entry.Kind == "plugin" {
			if plugins[entry.PluginID] {
				return errors.New("WORKSPACE_SELECTION_DUPLICATE_PLUGIN")
			}
			plugins[entry.PluginID] = true
		}
	}
	seenBindings := map[string]bool{}
	for _, binding := range selection.Bindings {
		if err := validateResourceBinding(binding); err != nil {
			return err
		}
		key := binding.Input + "\x00" + workspaceEntryKey(binding.EntryRef)
		if seenBindings[key] {
			return errors.New("WORKSPACE_SELECTION_DUPLICATE_BINDING")
		}
		seenBindings[key] = true
	}
	return nil
}

func validateCatalogEntryRef(ref contracts.CatalogEntryRef) error {
	if ref.SourceID == "" || ref.EntryID == "" || ref.Revision == "" {
		return errors.New("CATALOG_ENTRY_REF_INVALID")
	}
	switch ref.Kind {
	case "plugin", "resource", "case":
	default:
		return errors.New("CATALOG_ENTRY_KIND_INVALID")
	}
	return nil
}

func validateResourceBinding(binding contracts.ResourceBinding) error {
	if binding.Input == "" {
		return errors.New("RESOURCE_BINDING_INVALID")
	}
	if err := validateCatalogEntryRef(binding.EntryRef); err != nil {
		return err
	}
	switch binding.VersionPolicy {
	case "fixed", "track-branch", "follow-build":
	default:
		return errors.New("RESOURCE_BINDING_VERSION_POLICY_INVALID")
	}
	return nil
}

func workspaceEntryKey(ref contracts.CatalogEntryRef) string {
	return ref.SourceID + "\x00" + ref.Kind + "\x00" + ref.EntryID
}

func workspaceCatalogPackageKey(ref contracts.CatalogEntryRef) string {
	return workspaceEntryKey(ref) + "\x00" + ref.Revision
}

func sortWorkspaceSelection(selection *WorkspaceSelection) {
	sort.Slice(selection.Entries, func(i, j int) bool {
		return workspaceEntryKey(selection.Entries[i].Entry) < workspaceEntryKey(selection.Entries[j].Entry)
	})
	sort.Slice(selection.Bindings, func(i, j int) bool {
		left, right := selection.Bindings[i], selection.Bindings[j]
		if left.Input != right.Input {
			return left.Input < right.Input
		}
		return workspaceEntryKey(left.EntryRef) < workspaceEntryKey(right.EntryRef)
	})
	if selection.Entries == nil {
		selection.Entries = []WorkspaceEntry{}
	}
	if selection.Bindings == nil {
		selection.Bindings = []contracts.ResourceBinding{}
	}
}

func (m Manager) WorkspaceSelection(ctx context.Context, workspaceID string) (WorkspaceSelection, error) {
	_, _, selection, err := m.loadWorkspace(ctx, workspaceID)
	return selection, err
}

func (m Manager) WorkspacePlugins(ctx context.Context, workspaceID string) ([]Installed, error) {
	workspace, _, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	selected := map[string]bool{}
	plugins := []Installed{}
	for _, entry := range selection.Entries {
		if entry.Entry.Kind != "plugin" {
			continue
		}
		pluginID := entry.PluginID
		if pluginID == "" {
			pluginID = entry.Entry.EntryID
		}
		selected[pluginID] = true
		if !entry.Enabled {
			continue
		}
		plugin, release, err := m.AcquireWorkspace(ctx, workspaceID, entry.Entry.EntryID)
		if err != nil {
			return nil, err
		}
		plugins = append(plugins, plugin)
		release()
	}
	for _, pluginID := range workspace.Plugins {
		if selected[pluginID] {
			continue
		}
		plugin, release, err := m.Acquire(pluginID)
		if err != nil {
			return nil, err
		}
		plugins = append(plugins, plugin)
		release()
		selected[pluginID] = true
	}
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].ID < plugins[j].ID })
	return plugins, nil
}

func (m Manager) ResolveWorkspace(ctx context.Context, workspaceID, entryID string) (WorkspaceEntry, error) {
	if err := ctx.Err(); err != nil {
		return WorkspaceEntry{}, err
	}
	selection, err := m.WorkspaceSelection(ctx, workspaceID)
	if err != nil {
		return WorkspaceEntry{}, err
	}
	matched, err := selectWorkspaceEntry(selection, entryID)
	if err != nil {
		return WorkspaceEntry{}, err
	}
	if matched.Entry.Kind == "plugin" {
		pluginID := matched.PluginID
		if pluginID == "" {
			pluginID = matched.Entry.EntryID
		}
		if matched.Entry.Version == "" {
			return WorkspaceEntry{}, errors.New("PLUGIN_VERSION_NOT_SELECTED")
		}
		if _, found, err := m.installedCatalogPackage(pluginID, matched.Entry.Version); err != nil {
			return WorkspaceEntry{}, err
		} else if !found {
			return WorkspaceEntry{}, errors.New("PLUGIN_NOT_INSTALLED")
		}
	}
	return matched, nil
}

func selectWorkspaceEntry(selection WorkspaceSelection, entryID string) (WorkspaceEntry, error) {
	var matched *WorkspaceEntry
	for i := range selection.Entries {
		if selection.Entries[i].Entry.EntryID != entryID {
			continue
		}
		if matched != nil {
			return WorkspaceEntry{}, errors.New("WORKSPACE_ENTRY_AMBIGUOUS")
		}
		matched = &selection.Entries[i]
	}
	if matched == nil {
		return WorkspaceEntry{}, errors.New("PLUGIN_NOT_INSTALLED")
	}
	if !matched.Enabled {
		return WorkspaceEntry{}, errors.New("PLUGIN_DISABLED")
	}
	return *matched, nil
}

func (m Manager) AcquireWorkspace(ctx context.Context, workspaceID, entryID string) (Installed, func(), error) {
	if err := ctx.Err(); err != nil {
		return Installed{}, nil, err
	}
	_, _, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return Installed{}, nil, err
	}
	entry, err := selectWorkspaceEntry(selection, entryID)
	if err != nil {
		return Installed{}, nil, err
	}
	if entry.Entry.Kind != "plugin" {
		return Installed{}, nil, errors.New("PLUGIN_ENTRY_NOT_A_PLUGIN")
	}
	pluginID := entry.PluginID
	if pluginID == "" {
		pluginID = entry.Entry.EntryID
	}
	if entry.Entry.Version == "" {
		return Installed{}, nil, errors.New("PLUGIN_VERSION_NOT_SELECTED")
	}
	installed, release, err := m.acquireVersion(pluginID, entry.Entry.Version, false)
	if err != nil {
		if err.Error() == "PLUGIN_PACKAGE_UNAVAILABLE" {
			return Installed{}, nil, errors.New("PLUGIN_NOT_INSTALLED")
		}
		return Installed{}, nil, err
	}
	installed.Enabled = true
	return installed, release, nil
}

func (m Manager) WorkspaceRunBindings(ctx context.Context, workspaceID string) (contracts.RunBindings, error) {
	selection, err := m.WorkspaceSelection(ctx, workspaceID)
	if err != nil {
		return contracts.RunBindings{}, err
	}
	result := contracts.RunBindings{
		Plugins:   []contracts.CatalogEntryRef{},
		Resources: append([]contracts.ResourceBinding(nil), selection.Bindings...),
		Cases:     []contracts.CatalogEntryRef{},
	}
	for _, entry := range selection.Entries {
		if !entry.Enabled {
			continue
		}
		switch entry.Entry.Kind {
		case "plugin":
			result.Plugins = append(result.Plugins, entry.Entry)
		case "case":
			result.Cases = append(result.Cases, entry.Entry)
		}
	}
	sort.Slice(result.Plugins, func(i, j int) bool {
		return workspaceEntryKey(result.Plugins[i]) < workspaceEntryKey(result.Plugins[j])
	})
	sort.Slice(result.Cases, func(i, j int) bool {
		return workspaceEntryKey(result.Cases[i]) < workspaceEntryKey(result.Cases[j])
	})
	sort.Slice(result.Resources, func(i, j int) bool { return result.Resources[i].Input < result.Resources[j].Input })
	return result, nil
}

func (m Manager) CatalogPlan(ctx context.Context, workspaceID string, requested contracts.CatalogPlan, input WorkspaceCatalogInput) (contracts.CatalogPlan, error) {
	if err := ctx.Err(); err != nil {
		return contracts.CatalogPlan{}, err
	}
	workspace, _, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return contracts.CatalogPlan{}, err
	}
	return m.catalogPlan(ctx, selection, workspace.Plugins, requested, input)
}

func (m Manager) catalogPlan(ctx context.Context, selection WorkspaceSelection, workspacePluginIDs []string, requested contracts.CatalogPlan, input WorkspaceCatalogInput) (contracts.CatalogPlan, error) {
	packages, err := prepareWorkspacePackages(ctx, m, input.Packages)
	if err != nil {
		return contracts.CatalogPlan{}, err
	}
	result := contracts.CatalogPlan{
		Items:    make([]contracts.CatalogPlanItem, 0, len(requested.Items)),
		Bindings: append([]contracts.ResourceBinding(nil), requested.Bindings...),
	}
	if result.Bindings == nil {
		result.Bindings = []contracts.ResourceBinding{}
	}
	workspacePlugins := map[string]bool{}
	for _, pluginID := range workspacePluginIDs {
		if pluginID == "" || pluginID != strings.TrimSpace(pluginID) {
			return contracts.CatalogPlan{}, errors.New("WORKSPACE_PLUGIN_ID_INVALID")
		}
		workspacePlugins[pluginID] = true
	}
	pluginTargets := map[string]map[string]bool{}
	pluginEntries := map[string]map[string]bool{}
	seenEntries := map[string]bool{}
	for _, requestedItem := range requested.Items {
		switch requestedItem.Action {
		case "install", "mount", "upgrade", "remove", "publish":
		default:
			return contracts.CatalogPlan{}, errors.New("CATALOG_ACTION_INVALID")
		}
		if requestedItem.Action == "publish" {
			if requestedItem.Entry.EntryID == "" {
				return contracts.CatalogPlan{}, errors.New("CATALOG_ENTRY_REF_INVALID")
			}
			switch requestedItem.Entry.Kind {
			case "plugin", "resource", "case":
			default:
				return contracts.CatalogPlan{}, errors.New("CATALOG_ENTRY_KIND_INVALID")
			}
		} else if err = validateCatalogEntryRef(requestedItem.Entry); err != nil {
			return contracts.CatalogPlan{}, err
		}
		key := workspaceEntryKey(requestedItem.Entry)
		if seenEntries[key] {
			return contracts.CatalogPlan{}, errors.New("CATALOG_PLAN_DUPLICATE_ENTRY")
		}
		seenEntries[key] = true
		if requestedItem.Action == "publish" {
			result.Items = append(result.Items, normalizedPlanItem(requestedItem))
			continue
		}
		current, exists := workspaceEntryByRef(selection, requestedItem.Entry)
		item := normalizedPlanItem(requestedItem)
		item.ToRevision = requestedItem.Entry.Revision
		if exists {
			item.FromRevision = current.Entry.Revision
		}
		if requestedItem.Action == "remove" {
			if requestedItem.FromRevision != "" && (!exists || current.Entry.Revision != requestedItem.FromRevision) {
				item.Conflicts = append(item.Conflicts, planConflict("plan-stale", "计划中的起始修订与工作区当前选择不一致", []contracts.CatalogEntryRef{requestedItem.Entry}))
			}
			result.Items = append(result.Items, item)
			continue
		}
		workspacePackage, hasPackage := packages[workspaceCatalogPackageKey(requestedItem.Entry)]
		if hasPackage {
			if workspacePackage.Version != "" {
				item.Entry.Version = workspacePackage.Version
			}
			item.MissingPermissions = append(item.MissingPermissions, workspacePackage.MissingPermissions...)
		}
		if !exists && requestedItem.Entry.Kind == "plugin" {
			pluginID := entryPluginID(workspacePackage, WorkspaceEntry{}, requestedItem.Entry)
			if selected, selectedExists := workspaceEntryByPluginID(selection, pluginID); selectedExists {
				current = selected
				exists = true
				item.FromRevision = current.Entry.Revision
			}
		}
		if requestedItem.FromRevision != "" && (!exists || current.Entry.Revision != requestedItem.FromRevision) {
			item.Conflicts = append(item.Conflicts, planConflict("plan-stale", "计划中的起始修订与工作区当前选择不一致", []contracts.CatalogEntryRef{requestedItem.Entry}))
		}
		switch requestedItem.Entry.Kind {
		case "plugin":
			pluginID := entryPluginID(workspacePackage, current, requestedItem.Entry)
			if pluginID == "" {
				item.Conflicts = append(item.Conflicts, planConflict("plugin-id-missing", "插件条目没有声明可安装的 pluginId", []contracts.CatalogEntryRef{requestedItem.Entry}))
				result.Items = append(result.Items, item)
				continue
			}
			if version := targetVersion(workspacePackage, requestedItem.Entry); version != "" {
				item.Entry.Version = version
				if pluginTargets[pluginID] == nil {
					pluginTargets[pluginID] = map[string]bool{}
				}
				pluginTargets[pluginID][version] = true
			}
			if pluginEntries[pluginID] == nil {
				pluginEntries[pluginID] = map[string]bool{}
			}
			pluginEntries[pluginID][workspaceCatalogPackageKey(requestedItem.Entry)] = true
			installed, installedFound, installedErr := m.installedCatalogPackage(pluginID, targetVersion(workspacePackage, requestedItem.Entry))
			if installedErr != nil {
				return contracts.CatalogPlan{}, installedErr
			}
			if exists {
				if catalogPackageMatches(current, workspacePackage, installed) {
					item.Action = "mount"
				} else {
					item.Action = "upgrade"
				}
			} else if workspacePlugins[pluginID] {
				active, activeFound, activeErr := m.activeCatalogPackage(pluginID)
				if activeErr != nil {
					return contracts.CatalogPlan{}, activeErr
				}
				if activeFound && catalogPackageMatches(active, workspacePackage, active) {
					item.Action = "mount"
				} else {
					item.Action = "upgrade"
				}
			} else if installedFound {
				item.Action = "mount"
			} else {
				item.Action = "install"
			}
			if !installedFound && (workspacePackage.Source == "") && (item.Action == "install" || item.Action == "upgrade") {
				item.Conflicts = append(item.Conflicts, planConflict("package-source-missing", "目标版本未安装且没有可验证的包来源", []contracts.CatalogEntryRef{requestedItem.Entry}))
			}
		case "resource", "case":
			if exists {
				if current.Entry.Revision != requestedItem.Entry.Revision {
					item.Action = "upgrade"
				} else {
					item.Action = "mount"
				}
			} else {
				item.Action = "install"
			}
		}
		item.MissingPermissions = uniqueStrings(item.MissingPermissions)
		item.Conflicts = uniqueConflicts(item.Conflicts)
		result.Items = append(result.Items, item)
	}
	for pluginID, versions := range pluginTargets {
		if len(versions) < 2 {
			continue
		}
		entries := pluginTargetEntries(result.Items, pluginID, packages)
		for i := range result.Items {
			if entryPluginID(packages[workspaceCatalogPackageKey(result.Items[i].Entry)], WorkspaceEntry{}, result.Items[i].Entry) != pluginID {
				continue
			}
			result.Items[i].Conflicts = append(result.Items[i].Conflicts, planConflict("incompatible-plugin-version", "同一插件在一次计划中选择了不兼容版本", entries))
		}
	}
	for pluginID, entries := range pluginEntries {
		if len(entries) < 2 {
			continue
		}
		refs := pluginTargetEntries(result.Items, pluginID, packages)
		for i := range result.Items {
			if entryPluginID(packages[workspaceCatalogPackageKey(result.Items[i].Entry)], WorkspaceEntry{}, result.Items[i].Entry) != pluginID {
				continue
			}
			result.Items[i].Conflicts = append(result.Items[i].Conflicts, planConflict("duplicate-plugin-selection", "同一插件在一次计划中对应多个目录条目", refs))
		}
	}
	if err = applyPluginRequirements(input.Requirements, &result, packages); err != nil {
		return contracts.CatalogPlan{}, err
	}
	applyBindingAvailability(selection, &result)
	for i := range result.Items {
		result.Items[i].Conflicts = uniqueConflicts(result.Items[i].Conflicts)
		result.Items[i].MissingPermissions = uniqueStrings(result.Items[i].MissingPermissions)
	}
	return result, nil
}

func normalizedPlanItem(item contracts.CatalogPlanItem) contracts.CatalogPlanItem {
	item.Conflicts = uniqueConflicts(item.Conflicts)
	item.MissingPermissions = uniqueStrings(item.MissingPermissions)
	return item
}

func planConflict(code, message string, entries []contracts.CatalogEntryRef) map[string]any {
	return map[string]any{"code": code, "message": message, "entries": entries}
}

func uniqueConflicts(values []map[string]any) []map[string]any {
	if values == nil {
		return []map[string]any{}
	}
	seen := map[string]bool{}
	result := make([]map[string]any, 0, len(values))
	for _, value := range values {
		body, _ := json.Marshal(value)
		key := string(body)
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, value)
	}
	return result
}

func uniqueStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	seen := map[string]bool{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func prepareWorkspacePackages(ctx context.Context, m Manager, values []WorkspaceCatalogPackage) (map[string]WorkspaceCatalogPackage, error) {
	packages := map[string]WorkspaceCatalogPackage{}
	var envValues map[string]string
	for _, value := range values {
		if err := validateCatalogEntryRef(value.Entry); err != nil {
			return nil, err
		}
		key := workspaceCatalogPackageKey(value.Entry)
		if _, exists := packages[key]; exists {
			return nil, errors.New("CATALOG_PACKAGE_DUPLICATE")
		}
		if value.PluginID == "" && value.Entry.Kind == "plugin" {
			value.PluginID = value.Entry.EntryID
		}
		if value.Version == "" {
			value.Version = value.Entry.Version
		}
		entry := value
		var manifest Manifest
		if value.Source != "" && value.Entry.Kind == "plugin" {
			inspection, digest, err := inspectWorkspaceCatalogPackage(ctx, value, true)
			if err != nil {
				return nil, err
			}
			manifest = inspection
			value.Digest = digest
			if value.PluginID == "" {
				value.PluginID = manifest.ID
			}
			if value.Entry.Kind == "plugin" && manifest.ID != value.PluginID {
				return nil, errors.New("CATALOG_PACKAGE_ID_MISMATCH")
			}
			if value.Version != "" && manifest.Version != value.Version {
				return nil, errors.New("CATALOG_PACKAGE_VERSION_MISMATCH")
			}
			if value.Version == "" {
				value.Version = manifest.Version
				entry.Version = manifest.Version
			}
			if m.Env != nil {
				if envValues == nil {
					envValues, err = m.Env(ctx)
					if err != nil {
						return nil, err
					}
				}
				for _, name := range MissingRequiredEnv(Installed{Manifest: manifest}, envValues) {
					value.MissingPermissions = append(value.MissingPermissions, "env:"+name)
				}
			}
		} else if value.Entry.Kind == "plugin" {
			installed, found, err := m.selectedInstalled(value.PluginID, value.Version)
			if err != nil {
				return nil, err
			}
			if found {
				manifest = installed.Manifest
				value.Version = installed.Version
				entry.Version = installed.Version
				value.Digest, err = packageHash(installed.Directory)
				if err != nil {
					return nil, err
				}
				if m.Env != nil {
					if envValues == nil {
						envValues, err = m.Env(ctx)
						if err != nil {
							return nil, err
						}
					}
					for _, name := range MissingRequiredEnv(installed, envValues) {
						value.MissingPermissions = append(value.MissingPermissions, "env:"+name)
					}
				}
			}
		}
		entry = value
		entry.MissingPermissions = uniqueStrings(value.MissingPermissions)
		packages[key] = entry
	}
	return packages, nil
}

func inspectWorkspaceCatalogPackage(ctx context.Context, value WorkspaceCatalogPackage, verifyDigest bool) (Manifest, string, error) {
	if err := ctx.Err(); err != nil {
		return Manifest{}, "", err
	}
	manifest, err := ReadManifest(value.Source)
	if err != nil && goSourcePackage(value.Source) {
		manifest, err = readGoBuildManifest(value.Source)
	}
	if err != nil {
		return Manifest{}, "", fmt.Errorf("CATALOG_PACKAGE_INVALID: %s: %w", value.Entry.EntryID, err)
	}
	var digest string
	if verifyDigest {
		digest, err = catalogTrackedDirectoryDigest(ctx, value.Source)
		if err != nil {
			return Manifest{}, "", err
		}
		if value.Digest != "" && digest != value.Digest {
			return Manifest{}, "", errors.New("CATALOG_PACKAGE_DIGEST_MISMATCH")
		}
	}
	return manifest, digest, nil
}

func entryPluginID(value WorkspaceCatalogPackage, current WorkspaceEntry, ref contracts.CatalogEntryRef) string {
	if value.PluginID != "" {
		return value.PluginID
	}
	if current.PluginID != "" {
		return current.PluginID
	}
	if ref.Kind == "plugin" {
		return ref.EntryID
	}
	return ""
}

func targetVersion(value WorkspaceCatalogPackage, ref contracts.CatalogEntryRef) string {
	if value.Version != "" {
		return value.Version
	}
	return ref.Version
}

func workspaceEntryByRef(selection WorkspaceSelection, ref contracts.CatalogEntryRef) (WorkspaceEntry, bool) {
	key := workspaceEntryKey(ref)
	for _, value := range selection.Entries {
		if workspaceEntryKey(value.Entry) == key {
			return value, true
		}
	}
	return WorkspaceEntry{}, false
}

func workspaceEntryByPluginID(selection WorkspaceSelection, pluginID string) (WorkspaceEntry, bool) {
	if pluginID == "" {
		return WorkspaceEntry{}, false
	}
	for _, value := range selection.Entries {
		if value.Entry.Kind == "plugin" && value.PluginID == pluginID {
			return value, true
		}
	}
	return WorkspaceEntry{}, false
}

func catalogInstalled(installed Installed) (WorkspaceEntry, error) {
	digest, err := packageHash(installed.Directory)
	if err != nil {
		return WorkspaceEntry{}, err
	}
	return WorkspaceEntry{
		Entry: contracts.CatalogEntryRef{
			EntryID:     installed.ID,
			Kind:        "plugin",
			Revision:    installed.Version,
			DisplayName: installed.Name,
			Version:     installed.Version,
		},
		PluginID:        installed.ID,
		Enabled:         installed.Enabled,
		InstallBaseline: digest,
	}, nil
}

func (m Manager) installedCatalogPackage(pluginID, version string) (WorkspaceEntry, bool, error) {
	installed, found, err := m.selectedInstalled(pluginID, version)
	if err != nil {
		return WorkspaceEntry{}, false, err
	}
	if found {
		value, err := catalogInstalled(installed)
		if err != nil {
			return WorkspaceEntry{}, false, err
		}
		return value, true, nil
	}
	return WorkspaceEntry{}, false, nil
}

func (m Manager) selectedInstalled(pluginID, version string) (Installed, bool, error) {
	if pluginID == "" || version == "" {
		return Installed{}, false, nil
	}
	values, err := m.Versions(pluginID)
	if err != nil {
		if err.Error() == "PLUGIN_NOT_INSTALLED" {
			return Installed{}, false, nil
		}
		return Installed{}, false, err
	}
	for _, installed := range values {
		if installed.Version == version {
			return installed, true, nil
		}
	}
	return Installed{}, false, nil
}

func (m Manager) activeCatalogPackage(pluginID string) (WorkspaceEntry, bool, error) {
	values, err := m.Versions(pluginID)
	if err != nil {
		if err.Error() == "PLUGIN_NOT_INSTALLED" {
			return WorkspaceEntry{}, false, nil
		}
		return WorkspaceEntry{}, false, err
	}
	for _, installed := range values {
		if installed.Enabled {
			value, err := catalogInstalled(installed)
			if err != nil {
				return WorkspaceEntry{}, false, err
			}
			return value, true, nil
		}
	}
	return WorkspaceEntry{}, false, nil
}

func catalogPackageMatches(current WorkspaceEntry, target WorkspaceCatalogPackage, installed WorkspaceEntry) bool {
	if current.Entry.Revision != "" && target.Entry.Revision != "" && current.Entry.Revision == target.Entry.Revision {
		return true
	}
	if current.InstallBaseline != "" && target.Digest != "" && current.InstallBaseline == target.Digest {
		return true
	}
	if installed.InstallBaseline != "" && target.Digest != "" && installed.InstallBaseline == target.Digest {
		return true
	}
	return false
}

func pluginTargetEntries(items []contracts.CatalogPlanItem, pluginID string, packages map[string]WorkspaceCatalogPackage) []contracts.CatalogEntryRef {
	result := []contracts.CatalogEntryRef{}
	for _, item := range items {
		if item.Entry.Kind == "plugin" && entryPluginID(packages[workspaceCatalogPackageKey(item.Entry)], WorkspaceEntry{}, item.Entry) == pluginID {
			result = append(result, item.Entry)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return workspaceCatalogPackageKey(result[i]) < workspaceCatalogPackageKey(result[j])
	})
	return result
}

func applyPluginRequirements(requirements []WorkspacePluginRequirement, plan *contracts.CatalogPlan, packages map[string]WorkspaceCatalogPackage) error {
	byPlugin := map[string][]WorkspacePluginRequirement{}
	for _, requirement := range requirements {
		if requirement.PluginID == "" || requirement.Version == "" {
			return errors.New("WORKSPACE_PLUGIN_REQUIREMENT_INVALID")
		}
		if err := validateCatalogEntryRef(requirement.Entry); err != nil {
			return err
		}
		byPlugin[requirement.PluginID] = append(byPlugin[requirement.PluginID], requirement)
	}
	for pluginID, required := range byPlugin {
		versions := map[string]bool{}
		entries := []contracts.CatalogEntryRef{}
		for _, requirement := range required {
			versions[requirement.Version] = true
			entries = append(entries, requirement.Entry)
		}
		conflictingRequirement := len(versions) > 1
		pluginFound := false
		for i := range plan.Items {
			item := &plan.Items[i]
			if item.Entry.Kind != "plugin" || entryPluginID(packages[workspaceCatalogPackageKey(item.Entry)], WorkspaceEntry{}, item.Entry) != pluginID {
				continue
			}
			pluginFound = true
			if conflictingRequirement {
				item.Conflicts = append(item.Conflicts, planConflict("incompatible-plugin-version", "同一插件的 Case 依赖声明了不兼容版本", entries))
				continue
			}
			if !versions[targetVersion(packages[workspaceCatalogPackageKey(item.Entry)], item.Entry)] {
				item.Conflicts = append(item.Conflicts, planConflict("incompatible-plugin-version", "计划版本不满足 Case 声明的插件版本", entries))
			}
		}
		if conflictingRequirement && !pluginFound {
			requirementKeys := map[string]bool{}
			for _, requirement := range required {
				requirementKeys[workspaceCatalogPackageKey(requirement.Entry)] = true
			}
			for i := range plan.Items {
				if requirementKeys[workspaceCatalogPackageKey(plan.Items[i].Entry)] {
					plan.Items[i].Conflicts = append(plan.Items[i].Conflicts, planConflict("incompatible-plugin-version", "同一插件的 Case 依赖声明了不兼容版本", entries))
				}
			}
		}
	}
	return nil
}

func applyBindingAvailability(selection WorkspaceSelection, plan *contracts.CatalogPlan) {
	available := map[string]bool{}
	resourceEntries := []contracts.CatalogEntryRef{}
	for _, entry := range selection.Entries {
		if entry.Enabled {
			available[workspaceCatalogPackageKey(entry.Entry)] = true
		}
	}
	for _, item := range plan.Items {
		if item.Action == "remove" {
			continue
		}
		available[workspaceCatalogPackageKey(item.Entry)] = true
		if item.Entry.Kind == "resource" {
			resourceEntries = append(resourceEntries, item.Entry)
		}
	}
	for i := range plan.Bindings {
		binding := &plan.Bindings[i]
		if err := validateResourceBinding(*binding); err != nil {
			addBindingConflict(plan, *binding, planConflict("resource-binding-invalid", "资源绑定缺少必要字段或版本策略无效", []contracts.CatalogEntryRef{binding.EntryRef}))
			continue
		}
		if binding.EntryRef.Kind != "resource" {
			conflict := planConflict("resource-kind-invalid", "绑定目标不是资源条目", []contracts.CatalogEntryRef{binding.EntryRef})
			addBindingConflict(plan, *binding, conflict)
			continue
		}
		if !available[workspaceCatalogPackageKey(binding.EntryRef)] {
			conflict := planConflict("missing-compatible-resource", "绑定资源没有安装或没有出现在本次计划中", resourceEntries)
			addBindingConflict(plan, *binding, conflict)
		}
		if binding.VersionPolicy != "follow-build" && binding.ResolvedRevision == "" {
			binding.ResolvedRevision = binding.EntryRef.Revision
		}
	}
}

func addBindingConflict(plan *contracts.CatalogPlan, binding contracts.ResourceBinding, conflict map[string]any) {
	pluginID := binding.Input
	if index := strings.Index(pluginID, ":"); index >= 0 {
		pluginID = pluginID[:index]
	}
	for i := range plan.Items {
		if plan.Items[i].Entry.Kind != "plugin" || plan.Items[i].Entry.EntryID != pluginID {
			continue
		}
		plan.Items[i].Conflicts = append(plan.Items[i].Conflicts, conflict)
		return
	}
	for i := range plan.Items {
		if plan.Items[i].Entry.Kind == "resource" {
			plan.Items[i].Conflicts = append(plan.Items[i].Conflicts, conflict)
			return
		}
	}
	if len(plan.Items) != 0 {
		plan.Items[0].Conflicts = append(plan.Items[0].Conflicts, conflict)
	}
}

func (m Manager) CatalogApply(ctx context.Context, workspaceID string, requested contracts.CatalogPlan, packages []WorkspaceCatalogPackage) (contracts.CatalogPlan, error) {
	if err := ctx.Err(); err != nil {
		return contracts.CatalogPlan{}, err
	}
	for _, item := range requested.Items {
		if len(item.Conflicts) != 0 {
			return contracts.CatalogPlan{}, errors.New("CATALOG_PLAN_CONFLICT")
		}
		if len(item.MissingPermissions) != 0 {
			return contracts.CatalogPlan{}, errors.New("CATALOG_PLAN_PERMISSION_MISSING")
		}
	}
	workspace, revision, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return contracts.CatalogPlan{}, err
	}
	plan, err := m.catalogPlan(ctx, selection, workspace.Plugins, requested, WorkspaceCatalogInput{Packages: packages})
	if err != nil {
		return contracts.CatalogPlan{}, err
	}
	for _, item := range plan.Items {
		if len(item.Conflicts) != 0 || len(item.MissingPermissions) != 0 {
			if len(item.Conflicts) != 0 {
				return contracts.CatalogPlan{}, errors.New("CATALOG_PLAN_CONFLICT")
			}
			return contracts.CatalogPlan{}, errors.New("CATALOG_PLAN_PERMISSION_MISSING")
		}
	}
	packageMap, err := prepareWorkspacePackages(ctx, m, packages)
	if err != nil {
		return contracts.CatalogPlan{}, err
	}
	toInstall := []WorkspaceCatalogPackage{}
	for _, item := range plan.Items {
		if item.Entry.Kind != "plugin" || item.Action != "install" && item.Action != "upgrade" {
			continue
		}
		value := packageMap[workspaceCatalogPackageKey(item.Entry)]
		current, _ := workspaceEntryByRef(selection, item.Entry)
		if current.PluginID == "" {
			fallbackID := entryPluginID(value, WorkspaceEntry{}, item.Entry)
			current, _ = workspaceEntryByPluginID(selection, fallbackID)
		}
		pluginID := entryPluginID(value, current, item.Entry)
		version := targetVersion(value, item.Entry)
		_, installed, err := m.installedCatalogPackage(pluginID, version)
		if err != nil {
			return contracts.CatalogPlan{}, err
		}
		if installed {
			continue
		}
		if value.Source == "" {
			return contracts.CatalogPlan{}, errors.New("CATALOG_PACKAGE_SOURCE_REQUIRED")
		}
		toInstall = append(toInstall, value)
	}
	for index, value := range toInstall {
		if !goSourcePackage(value.Source) {
			continue
		}
		if value.Digest != "" {
			sourceDigest, err := catalogTrackedDirectoryDigest(ctx, value.Source)
			if err != nil {
				return contracts.CatalogPlan{}, err
			}
			if sourceDigest != value.Digest {
				return contracts.CatalogPlan{}, errors.New("CATALOG_PACKAGE_DIGEST_MISMATCH")
			}
		}
		value.Digest = ""
		toInstall[index].Digest = ""
		entryID := value.Entry.EntryID
		var progress func(phase, detail string)
		if m.CompileProgress != nil {
			report := m.CompileProgress
			progress = func(phase, detail string) { report(entryID, phase, detail) }
		}
		built, err := BuildGoPlugin(ctx, m, value.Source, progress)
		if err != nil {
			return contracts.CatalogPlan{}, err
		}
		if m.CompileProgress != nil {
			m.CompileProgress(entryID, "install", "handing to install")
		}
		toInstall[index].Source = built
	}
	for _, value := range toInstall {
		manifest, _, err := inspectWorkspaceCatalogPackage(ctx, value, false)
		if err != nil {
			return contracts.CatalogPlan{}, err
		}
		if manifest.ID != value.PluginID || manifest.Version != value.Version {
			return contracts.CatalogPlan{}, errors.New("CATALOG_PACKAGE_MANIFEST_MISMATCH")
		}
		if !ProtocolCompatible(contracts.ProtocolVersion, manifest.MinProtocol) {
			return contracts.CatalogPlan{}, errors.New("PLUGIN_PROTOCOL_INCOMPATIBLE")
		}
	}
	for _, value := range toInstall {
		if _, err = m.Install(ctx, value.Source, contracts.CommandNamespaces()); err != nil {
			return contracts.CatalogPlan{}, err
		}
	}
	for _, item := range plan.Items {
		if item.Entry.Kind != "case" {
			continue
		}
		if item.Action != "install" && item.Action != "upgrade" && item.FromRevision == item.ToRevision {
			continue
		}
		value := packageMap[workspaceCatalogPackageKey(item.Entry)]
		if value.Source == "" {
			return contracts.CatalogPlan{}, errors.New("CATALOG_CASE_SOURCE_REQUIRED")
		}
		if _, err = casepkg.Install(value.Source, workspace.Root); err != nil {
			return contracts.CatalogPlan{}, err
		}
	}
	updated := WorkspaceSelection{
		WorkspaceID: workspaceID,
		Entries:     append([]WorkspaceEntry(nil), selection.Entries...),
		Bindings:    append([]contracts.ResourceBinding(nil), selection.Bindings...),
	}
	// Plan bindings merge into the existing selection instead of replacing
	// it: install/remove plans carry no bindings at all, so replacement
	// would silently drop every mounted resource on an unrelated plugin
	// install. There is no unbind entry point today; when one appears it
	// needs an explicit removal signal rather than absence from the list.
	for _, binding := range plan.Bindings {
		key := binding.Input + "\x00" + workspaceEntryKey(binding.EntryRef)
		replaced := false
		for index := range updated.Bindings {
			if updated.Bindings[index].Input+"\x00"+workspaceEntryKey(updated.Bindings[index].EntryRef) == key {
				updated.Bindings[index] = binding
				replaced = true
				break
			}
		}
		if !replaced {
			updated.Bindings = append(updated.Bindings, binding)
		}
	}
	for _, item := range plan.Items {
		key := workspaceEntryKey(item.Entry)
		switch item.Action {
		case "remove":
			for i := range updated.Entries {
				if workspaceEntryKey(updated.Entries[i].Entry) == key {
					updated.Entries[i].Enabled = false
					break
				}
			}
		case "install", "mount", "upgrade":
			entry := WorkspaceEntry{Entry: item.Entry, Enabled: true}
			if item.Entry.Kind == "plugin" {
				value := packageMap[workspaceCatalogPackageKey(item.Entry)]
				current, _ := workspaceEntryByRef(selection, item.Entry)
				if current.PluginID == "" {
					fallbackID := entryPluginID(value, WorkspaceEntry{}, item.Entry)
					current, _ = workspaceEntryByPluginID(selection, fallbackID)
				}
				entry.PluginID = entryPluginID(value, current, item.Entry)
				entry.Entry.Version = targetVersion(value, item.Entry)
				if installed, ok, err := m.installedCatalogPackage(entry.PluginID, entry.Entry.Version); err != nil {
					return contracts.CatalogPlan{}, err
				} else if ok {
					entry.InstallBaseline = installed.InstallBaseline
				}
				if value.Digest != "" {
					entry.InstallBaseline = value.Digest
				}
				for i := 0; i < len(updated.Entries); {
					if updated.Entries[i].Entry.Kind == "plugin" && updated.Entries[i].PluginID == entry.PluginID && workspaceEntryKey(updated.Entries[i].Entry) != key {
						updated.Entries = append(updated.Entries[:i], updated.Entries[i+1:]...)
						continue
					}
					i++
				}
			} else {
				entry.InstallBaseline = item.Entry.Revision
			}
			for i := range updated.Entries {
				if workspaceEntryKey(updated.Entries[i].Entry) == key {
					updated.Entries[i] = entry
					break
				}
			}
			if _, exists := workspaceEntryByRef(updated, item.Entry); !exists {
				updated.Entries = append(updated.Entries, entry)
			}
		}
	}
	sortWorkspaceSelection(&updated)
	if err = m.saveWorkspaceSelection(ctx, workspace, revision, updated); err != nil {
		return contracts.CatalogPlan{}, err
	}
	return plan, nil
}
