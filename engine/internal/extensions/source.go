package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
)

// A plugin source is somewhere installable plugin packages are published.
// Two kinds exist: the company GitLab store (Store) and a local directory
// source (LocalSource) for development and offline distribution. Neither
// kind accepts uploads; publishing happens in GitLab or by copying files.

// LocalSource is a directory publishing plugins without any server: an index
// file vilox-plugin-index.json at its root names each plugin and the package
// path (a subdirectory or zip) relative to the root. The same index schema
// the GitLab store publishes applies, so a local mirror of the company index
// is a valid source.
type LocalSource struct {
	Root string
}

// LocalSourceFromEnv resolves the configured local source directory. A nil
// source means none is configured.
func LocalSourceFromEnv() *LocalSource {
	root := os.Getenv("VILOX_PLUGIN_LOCAL_SOURCE")
	if root == "" {
		return nil
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return &LocalSource{Root: ""}
	}
	return &LocalSource{Root: root}
}

// Index reads the local source's published plugin entries. Package paths are
// validated to stay inside the source root.
func (s *LocalSource) Index() ([]StoreEntry, error) {
	if s == nil || s.Root == "" {
		return nil, errors.New("PLUGIN_SOURCE_NOT_CONFIGURED")
	}
	body, err := os.ReadFile(filepath.Join(s.Root, "vilox-plugin-index.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("PLUGIN_SOURCE_INDEX_NOT_FOUND")
	}
	if err != nil {
		return nil, err
	}
	var index struct {
		Plugins []StoreEntry `json:"plugins"`
	}
	if err := json.Unmarshal(body, &index); err != nil {
		return nil, errors.New("PLUGIN_SOURCE_INDEX_INVALID")
	}
	for _, entry := range index.Plugins {
		if !identifier.MatchString(entry.ID) || !version.MatchString(entry.Version) || !RelativePath(entry.Path) {
			return nil, errors.New("PLUGIN_SOURCE_INDEX_INVALID")
		}
		switch entry.ScanStatus {
		case "", "passed", "warnings", "failed":
		default:
			return nil, errors.New("PLUGIN_SOURCE_INDEX_INVALID")
		}
	}
	if index.Plugins == nil {
		index.Plugins = []StoreEntry{}
	}
	return index.Plugins, nil
}

// PackagePath resolves one index entry to its on-disk package path, refusing
// anything outside the source root.
func (s *LocalSource) PackagePath(entry StoreEntry) (string, error) {
	if s == nil || s.Root == "" {
		return "", errors.New("PLUGIN_SOURCE_NOT_CONFIGURED")
	}
	if !RelativePath(entry.Path) {
		return "", errors.New("PLUGIN_PATH_INVALID")
	}
	path := filepath.Join(s.Root, entry.Path)
	info, err := os.Stat(path)
	if err != nil {
		return "", errors.New("PLUGIN_SOURCE_PACKAGE_MISSING")
	}
	// A source package is either an unpacked directory or one archive. The
	// archive extensions are the ones the packager and direct --source
	// installs already accept: .zip generically, .vilox-plugin as the
	// product's own package artifact.
	if info.IsDir() {
		return path, nil
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("PLUGIN_SOURCE_PACKAGE_MISSING")
	}
	switch filepath.Ext(path) {
	case ".zip", ".vilox-plugin":
	default:
		return "", errors.New("PLUGIN_SOURCE_PACKAGE_MISSING")
	}
	return path, nil
}

// PluginStatus is the unified store-facing state of one plugin across every
// configured source: what is published, what is installed, and whether an
// update exists. Studio renders this directly; it never recomputes the
// join itself.
type PluginStatus struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description,omitempty"`
	Source      string   `json:"source"`
	Commit      string   `json:"commit,omitempty"`
	ScanStatus  string   `json:"scanStatus,omitempty"`
	State       string   `json:"state"`
	Installed   string   `json:"installedVersion,omitempty"`
	MissingEnv  []string `json:"missingEnv,omitempty"`
}

// Plugin states. sourceUnreachable is reported once for the source as a
// whole rather than per plugin; see SourcesStatus.
const (
	StateAvailable       = "available"
	StateInstalled       = "installed"
	StateUpdateAvailable = "updateAvailable"
)

// SourcesStatus is the aggregate answer to "what can I install and what
// needs attention": per-plugin states plus per-source reachability.
type SourcesStatus struct {
	Plugins          []PluginStatus `json:"plugins"`
	StoreUnreachable string         `json:"storeUnreachable,omitempty"`
	LocalUnreachable string         `json:"localUnreachable,omitempty"`
}

// JoinSources joins every configured source's index with local install state
// and update-check verdicts into one per-plugin status list. A source that
// cannot be read does not fail the whole answer; it is reported in the
// unreachable fields so the caller can show "source unreachable" next to the
// plugins it did get.
func (m Manager) JoinSources(ctx context.Context, store *Store, local *LocalSource, envValues map[string]string) SourcesStatus {
	out := SourcesStatus{Plugins: []PluginStatus{}}
	seen := map[string]bool{}
	installed := map[string]Installed{}
	if plugins, err := m.List(); err == nil {
		for _, plugin := range plugins {
			installed[plugin.ID] = plugin
		}
	}
	checks := map[string]CheckResult{}
	if store != nil {
		if results, err := m.CheckUpdates(ctx, "", store); err == nil {
			for _, result := range results {
				checks[result.PluginID] = result
			}
		}
	}

	type sourcedEntry struct {
		entry  StoreEntry
		source string
	}
	var entries []sourcedEntry
	if store != nil {
		if index, err := store.Index(ctx); err != nil {
			out.StoreUnreachable = "store"
		} else {
			for _, entry := range index {
				entries = append(entries, sourcedEntry{entry, "store"})
			}
		}
	}
	if local != nil && local.Root != "" {
		if index, err := local.Index(); err != nil {
			out.LocalUnreachable = "local"
		} else {
			for _, entry := range index {
				entries = append(entries, sourcedEntry{entry, "local"})
			}
		}
	}

	for _, sourced := range entries {
		entry := sourced.entry
		if seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		status := PluginStatus{
			ID:         entry.ID,
			Name:       entry.Name,
			Version:    entry.Version,
			Commit:     entry.Commit,
			ScanStatus: entry.ScanStatus,
			Source:     sourced.source,
			State:      StateAvailable,
		}
		if entry.Name == "" {
			status.Name = entry.ID
		}
		if plugin, ok := installed[entry.ID]; ok {
			status.State = StateInstalled
			status.Installed = plugin.Version
			if check, ok := checks[entry.ID]; ok && check.Status == "update" {
				status.State = StateUpdateAvailable
			}
			status.MissingEnv = MissingRequiredEnv(plugin, envValues)
		}
		delete(installed, entry.ID)
		out.Plugins = append(out.Plugins, status)
	}
	// Installed plugins no source publishes anymore still appear, so their
	// update state and credential gaps stay visible.
	for id, plugin := range installed {
		status := PluginStatus{
			ID:         id,
			Name:       plugin.Name,
			State:      StateInstalled,
			Installed:  plugin.Version,
			Version:    plugin.Version,
			MissingEnv: MissingRequiredEnv(plugin, envValues),
		}
		if check, ok := checks[id]; ok {
			switch check.Status {
			case "update":
				status.State = StateUpdateAvailable
			}
		}
		out.Plugins = append(out.Plugins, status)
	}
	sort.Slice(out.Plugins, func(i, j int) bool { return out.Plugins[i].ID < out.Plugins[j].ID })
	return out
}
