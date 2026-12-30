package extensions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/vilox-io/vilox/engine/contracts"
)

func (m Manager) scopedWorkspaceID() (string, error) {
	if m.WorkspaceID == "" {
		return "", errors.New("WORKSPACE_REQUIRED")
	}
	return m.WorkspaceID, nil
}

func (m Manager) ListWorkspacePlugins(ctx context.Context, workspaceID string) ([]Installed, error) {
	return m.listWorkspacePlugins(ctx, workspaceID, true)
}

func (m Manager) listWorkspacePlugins(ctx context.Context, workspaceID string, includeDisabled bool) ([]Installed, error) {
	_, _, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	return m.SelectedPlugins(selection, includeDisabled)
}

func (m Manager) SelectedPlugins(selection WorkspaceSelection, includeDisabled bool) ([]Installed, error) {
	plugins := []Installed{}
	for _, entry := range selection.Entries {
		if entry.Entry.Kind != "plugin" {
			continue
		}
		pluginID := workspacePluginIDOf(entry)
		// Ambient integrations (build, decoding and environment) must not
		// acquire optional vision dependencies through workspace enumeration.
		if !includeDisabled && (!entry.Enabled || entry.CapabilityOnly) {
			continue
		}
		if entry.Entry.Version == "" {
			return nil, errors.New("PLUGIN_VERSION_NOT_SELECTED")
		}
		plugin, err := m.VerifiedVersion(pluginID, entry.Entry.Version)
		if err != nil {
			if err.Error() == "PLUGIN_PACKAGE_UNAVAILABLE" {
				return nil, errors.New("PLUGIN_NOT_INSTALLED")
			}
			return nil, err
		}
		if entry.Entry.PackageDigest != "" && entry.Entry.PackageDigest != plugin.PackageDigest {
			return nil, errors.New("PLUGIN_PACKAGE_DIGEST_MISMATCH")
		}
		plugin.EntryRef = entry.Entry
		plugin.Enabled = entry.Enabled
		plugins = append(plugins, plugin)
	}
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].ID < plugins[j].ID })
	return plugins, nil
}

func (m Manager) InstallForWorkspace(ctx context.Context, source string, reserved []string) (Installed, error) {
	workspaceID, err := m.scopedWorkspaceID()
	if err != nil {
		return Installed{}, err
	}
	workspace, revision, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return Installed{}, err
	}
	if err = ctx.Err(); err != nil {
		return Installed{}, err
	}
	installed, err := m.install(ctx, source, reserved, "", false)
	if err != nil {
		return Installed{}, err
	}
	entry := WorkspaceEntry{
		Entry: contracts.CatalogEntryRef{
			SourceID:      "local",
			Kind:          "plugin",
			EntryID:       installed.ID,
			Version:       installed.Version,
			Revision:      installed.Version,
			PackageDigest: installed.PackageDigest,
			DisplayName:   installed.Name,
		},
		PluginID:       installed.ID,
		CapabilityOnly: capabilityOnly(installed.Manifest),
		Enabled:        true,
	}
	existing, exists := workspaceEntryByPluginID(selection, installed.ID)
	if exists && !sameWorkspacePluginEntry(existing, entry) {
		if err := workspacePluginDependencyError(selection, installed.ID, existing); err != nil {
			return Installed{}, err
		}
	}
	updated := copyWorkspaceSelection(selection)
	updated.Entries = slices.DeleteFunc(updated.Entries, func(value WorkspaceEntry) bool {
		return value.Entry.Kind == "plugin" && workspacePluginIDOf(value) == installed.ID
	})
	updated.Entries = append(updated.Entries, entry)
	updated.Bindings = pruneUndeclaredPluginResourceBindings(updated.Bindings, installed.ID, installed.Manifest)
	sortWorkspaceSelection(&updated)
	if err = m.saveWorkspaceSelection(ctx, workspace, revision, updated, nil); err != nil {
		return Installed{}, err
	}
	installed.EntryRef = entry.Entry
	installed.Enabled = true
	return installed, nil
}

func (m Manager) EnableForWorkspace(ctx context.Context, id string, enabled bool) (Installed, error) {
	workspaceID, err := m.scopedWorkspaceID()
	if err != nil {
		return Installed{}, err
	}
	workspace, revision, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return Installed{}, err
	}
	index := workspacePluginEntryIndex(selection, id)
	if index < 0 {
		return Installed{}, errors.New("PLUGIN_NOT_INSTALLED")
	}
	entry := selection.Entries[index]
	if entry.Entry.Version == "" {
		return Installed{}, errors.New("PLUGIN_VERSION_NOT_SELECTED")
	}
	installed, err := m.VerifiedVersion(id, entry.Entry.Version)
	if err != nil {
		if err.Error() == "PLUGIN_PACKAGE_UNAVAILABLE" {
			return Installed{}, errors.New("PLUGIN_NOT_INSTALLED")
		}
		return Installed{}, err
	}
	if entry.Entry.PackageDigest != "" && entry.Entry.PackageDigest != installed.PackageDigest {
		return Installed{}, errors.New("PLUGIN_PACKAGE_DIGEST_MISMATCH")
	}
	if !enabled && entry.Enabled {
		if err := workspacePluginDependencyError(selection, id, entry); err != nil {
			return Installed{}, err
		}
	}
	installed.EntryRef = entry.Entry
	if entry.Enabled == enabled {
		installed.Enabled = enabled
		return installed, nil
	}
	updated := copyWorkspaceSelection(selection)
	entry.Enabled = enabled
	updated.Entries[index] = entry
	sortWorkspaceSelection(&updated)
	if err = m.saveWorkspaceSelection(ctx, workspace, revision, updated, nil); err != nil {
		return Installed{}, err
	}
	installed.Enabled = enabled
	return installed, nil
}

func (m Manager) RemoveForWorkspace(ctx context.Context, id string) error {
	workspaceID, err := m.scopedWorkspaceID()
	if err != nil {
		return err
	}
	workspace, revision, selection, err := m.loadWorkspace(ctx, workspaceID)
	if err != nil {
		return err
	}
	index := workspacePluginEntryIndex(selection, id)
	if index < 0 {
		return errors.New("PLUGIN_NOT_INSTALLED")
	}
	updated := copyWorkspaceSelection(selection)
	entry := selection.Entries[index]
	if err := workspacePluginDependencyError(selection, id, entry); err != nil {
		return err
	}
	updated.Entries = slices.Delete(updated.Entries, index, index+1)
	updated.Bindings = removePluginResourceBindings(updated.Bindings, workspacePluginIDOf(entry))
	sortWorkspaceSelection(&updated)
	return m.saveWorkspaceSelection(ctx, workspace, revision, updated, nil)
}

func workspacePluginIDOf(entry WorkspaceEntry) string {
	if entry.PluginID != "" {
		return entry.PluginID
	}
	return entry.Entry.EntryID
}

func workspacePluginEntryIndex(selection WorkspaceSelection, pluginID string) int {
	for index, entry := range selection.Entries {
		if entry.Entry.Kind == "plugin" && workspacePluginIDOf(entry) == pluginID {
			return index
		}
	}
	return -1
}

func copyWorkspaceSelection(selection WorkspaceSelection) WorkspaceSelection {
	return WorkspaceSelection{
		WorkspaceID: selection.WorkspaceID,
		Providers:   slices.Clone(selection.Providers),
		Entries:     append([]WorkspaceEntry(nil), selection.Entries...),
		Bindings:    append([]contracts.ResourceBinding(nil), selection.Bindings...),
	}
}

func sameWorkspacePluginEntry(left, right WorkspaceEntry) bool {
	return workspacePluginIDOf(left) == workspacePluginIDOf(right) &&
		left.Entry.SourceID == right.Entry.SourceID &&
		left.Entry.Kind == right.Entry.Kind &&
		left.Entry.EntryID == right.Entry.EntryID &&
		left.Entry.Revision == right.Entry.Revision &&
		left.Entry.Version == right.Entry.Version &&
		left.Entry.PackageDigest == right.Entry.PackageDigest
}

func workspacePluginDependencyError(selection WorkspaceSelection, pluginID string, target WorkspaceEntry) error {
	entryID := target.Entry.EntryID
	for _, entry := range selection.Entries {
		if !entry.Enabled || entry.Entry.Kind != "case" {
			continue
		}
		for _, dependency := range entry.Dependencies {
			if dependency.Kind != "plugin" {
				continue
			}
			if dependency.EntryID != pluginID && (entryID == "" || dependency.EntryID != entryID) {
				continue
			}
			return fmt.Errorf("CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE: %s requires %s", entry.Entry.EntryID, pluginID)
		}
	}
	return nil
}
