package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/envvars"
	"dev.vilox/engine/internal/extensions"
)

func (s *Server) pluginOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	m := extensions.Manager{Root: s.Store.Root, WorkspaceStore: s.Store}
	if r.WorkspaceID != "" {
		service := &envvars.Service{Store: s.Store}
		workspace := r.WorkspaceID
		m.Env = func(ctx context.Context) (map[string]string, error) {
			return service.Resolve(ctx, workspace)
		}
	}
	x := r.Params
	switch r.Method {
	case "plugin.list":
		return m.List()
	case "plugin.install":
		return s.pluginInstall(ctx, m, x)
	case "plugin.enable":
		return m.Enable(str(x, "pluginId"), boolean(x, "enabled"))
	case "plugin.remove":
		err := m.Remove(str(x, "pluginId"))
		return map[string]any{"removed": err == nil}, err
	case "plugin.call":
		plugins, err := m.List()
		if err != nil {
			return nil, err
		}
		pluginID, actionID := str(x, "pluginId"), str(x, "action")
		for _, plugin := range plugins {
			if plugin.ID != pluginID {
				continue
			}
			if plugin.Problem != "" {
				return nil, errors.New("PLUGIN_PACKAGE_UNAVAILABLE")
			}
			if !plugin.Enabled {
				return nil, errors.New("PLUGIN_DISABLED")
			}
			for _, action := range plugin.Actions {
				if action.ID != actionID {
					continue
				}
				input := map[string]any{}
				if raw := x["input"]; raw != nil {
					if input, err = decodeParams[map[string]any](raw); err != nil {
						return nil, err
					}
				}
				payload, err := json.Marshal(input)
				if err != nil {
					return nil, err
				}
				_, output, err := m.RunCommand(ctx, plugin.ID, plugin.Version, action.Command, payload)
				return output, err
			}
		}
		return nil, errors.New("PLUGIN_ACTION_NOT_FOUND")
	case "plugin.settings.get":
		return m.ReadSettings(str(x, "pluginId"))
	case "plugin.settings.set":
		values, err := decodeParams[map[string]string](x["values"])
		if err != nil {
			return nil, err
		}
		return m.SetSettings(str(x, "pluginId"), values)
	case "plugin.invoke":
		return s.pluginInvoke(ctx, m, x)
	case "plugin.store.list":
		return s.pluginStoreList(ctx, m)
	case "plugin.store.sources":
		return s.pluginStoreSources(ctx, m, r)
	case "plugin.check":
		return m.CheckUpdates(ctx, str(x, "pluginId"), extensions.StoreFromEnv())
	case "plugin.update":
		return m.Update(ctx, str(x, "pluginId"), extensions.StoreFromEnv(), contracts.CommandNamespaces())
	}
	return nil, errors.New("UNKNOWN_METHOD")
}

// pluginInvoke routes one operation of a schemaVersion 2 plugin: input is
// validated against the operation's declared input schema, the command runs
// as any declared plugin command does, and output is validated against the
// declared output schema. The CLI <platform> projection is a thin argv
// rewrite onto this method.
func (s *Server) pluginInvoke(ctx context.Context, m extensions.Manager, x map[string]any) (any, error) {
	plugins, err := m.List()
	if err != nil {
		return nil, err
	}
	pluginID, operationID := str(x, "pluginId"), str(x, "operation")
	for _, plugin := range plugins {
		if plugin.ID != pluginID {
			continue
		}
		if plugin.Problem != "" {
			return nil, errors.New("PLUGIN_PACKAGE_UNAVAILABLE")
		}
		if !plugin.Enabled {
			return nil, errors.New("PLUGIN_DISABLED")
		}
		for _, operation := range plugin.Operations {
			if operation.ID != operationID {
				continue
			}
			return s.invokeOperation(ctx, m, plugin, operation, x["input"])
		}
		return nil, errors.New("PLUGIN_OPERATION_NOT_FOUND")
	}
	return nil, errors.New("PLUGIN_NOT_FOUND")
}

// invokeOperation runs one v2 operation with schema validation on both sides,
// shared between plugin.invoke and the case-runtime dispatch.
func (s *Server) invokeOperation(ctx context.Context, m extensions.Manager, plugin extensions.Installed, operation extensions.Operation, rawInput any) (any, error) {
	input := map[string]any{}
	var err error
	if rawInput != nil {
		if input, err = decodeParams[map[string]any](rawInput); err != nil {
			return nil, errors.New("PLUGIN_OPERATION_INPUT_INVALID")
		}
	}
	if len(operation.Input) != 0 {
		var document map[string]any
		if err = json.Unmarshal(operation.Input, &document); err != nil {
			return nil, errors.New("PLUGIN_OPERATION_SCHEMA_INVALID")
		}
		if err = contracts.ValidateJSONSchema(document, input); err != nil {
			return nil, errors.New("PLUGIN_OPERATION_INPUT_INVALID")
		}
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	_, output, err := m.RunCommand(ctx, plugin.ID, plugin.Version, operation.Command, payload)
	if err != nil {
		return nil, err
	}
	if len(operation.Output) != 0 {
		var document map[string]any
		if err = json.Unmarshal(operation.Output, &document); err != nil {
			return nil, errors.New("PLUGIN_OPERATION_SCHEMA_INVALID")
		}
		if err = contracts.ValidateJSONSchema(document, output); err != nil {
			return nil, errors.New("PLUGIN_OPERATION_OUTPUT_INVALID")
		}
	}
	return output, nil
}

// pluginStoreList joins the store index with local install state so callers
// see what is published and whether it is already installed.
func (s *Server) pluginStoreList(ctx context.Context, m extensions.Manager) (any, error) {
	store := extensions.StoreFromEnv()
	if store == nil {
		return nil, errors.New("PLUGIN_STORE_NOT_CONFIGURED")
	}
	entries, err := store.Index(ctx)
	if err != nil {
		return nil, err
	}
	installed := map[string]bool{}
	if plugins, err := m.List(); err == nil {
		for _, plugin := range plugins {
			installed[plugin.ID] = true
		}
	}
	result := []map[string]any{}
	for _, entry := range entries {
		result = append(result, map[string]any{
			"id":          entry.ID,
			"name":        entry.Name,
			"version":     entry.Version,
			"platform":    entry.Platform,
			"description": entry.Description,
			"commit":      entry.Commit,
			"scanStatus":  entry.ScanStatus,
			"installed":   installed[entry.ID],
		})
	}
	return result, nil
}

// pluginStoreSources answers the store page's whole question in one call: what
// is published where, what is installed, what has an update, which credentials
// are missing.
func (s *Server) pluginStoreSources(ctx context.Context, m extensions.Manager, r contracts.APIRequest) (any, error) {
	envValues := map[string]string{}
	if r.WorkspaceID != "" {
		resolved, err := s.envVarsService().Resolve(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		envValues = resolved
	}
	return m.JoinSources(ctx, extensions.StoreFromEnv(), extensions.LocalSourceFromEnv(), envValues), nil
}

// pluginInstall validates the install parameters in the dispatch layer: the
// caller either hands a local package path over verbatim (source) or names a
// plugin published in a configured source (storeId), never both. Source
// installs are operator-confirmed because the scan verdict is part of the
// publishing contract, and entries whose scan failed are never installed.
func (s *Server) pluginInstall(ctx context.Context, m extensions.Manager, x map[string]any) (any, error) {
	source, storeID := str(x, "source"), str(x, "storeId")
	if (source == "") == (storeID == "") {
		return nil, errors.New("PLUGIN_INSTALL_PARAMS_INVALID")
	}
	if source != "" {
		return m.Install(ctx, source, contracts.CommandNamespaces())
	}
	if !boolean(x, "confirm") {
		return nil, errors.New("PLUGIN_INSTALL_CONFIRM_REQUIRED")
	}
	return installFromSources(ctx, m, storeID, extensions.StoreFromEnv(), extensions.LocalSourceFromEnv())
}

func installFromSources(ctx context.Context, m extensions.Manager, storeID string, store *extensions.Store, local *extensions.LocalSource) (any, error) {
	if store == nil && (local == nil || local.Root == "") {
		return nil, errors.New("PLUGIN_SOURCE_NOT_CONFIGURED")
	}
	if store != nil {
		index, err := store.Index(ctx)
		if err != nil {
			return nil, err
		}
		for _, entry := range index {
			if entry.ID != storeID {
				continue
			}
			if entry.ScanStatus == "failed" {
				return nil, errors.New("PLUGIN_SCAN_FAILED")
			}
			return installFromStoreArchive(ctx, m, store, entry)
		}
	}
	if local == nil || local.Root == "" {
		return nil, errors.New("PLUGIN_NOT_IN_SOURCE")
	}
	index, err := local.Index()
	if err != nil {
		return nil, err
	}
	for _, entry := range index {
		if entry.ID != storeID {
			continue
		}
		if entry.ScanStatus == "failed" {
			return nil, errors.New("PLUGIN_SCAN_FAILED")
		}
		path, err := local.PackagePath(entry)
		if err != nil {
			return nil, err
		}
		return m.Install(ctx, path, contracts.CommandNamespaces())
	}
	return nil, errors.New("PLUGIN_NOT_IN_SOURCE")
}

// installFromStoreArchive downloads the store repository at the entry's
// pinned commit (its ref, or HEAD when neither is recorded) and extracts the
// plugin directory out of the archive into a staging directory. Everything
// temporary is removed when the install attempt ends, however it ends.
func installFromStoreArchive(ctx context.Context, m extensions.Manager, store *extensions.Store, entry extensions.StoreEntry) (any, error) {
	temp, err := os.MkdirTemp("", "vilox-plugin-install-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	ref := entry.Commit
	if ref == "" {
		ref = entry.Ref
	}
	if ref == "" {
		ref = "HEAD"
	}
	archivePath := filepath.Join(temp, "archive.zip")
	if err := store.DownloadArchive(ctx, ref, archivePath); err != nil {
		return nil, err
	}
	staging := filepath.Join(temp, "package")
	if err := os.MkdirAll(staging, 0700); err != nil {
		return nil, err
	}
	if err := extensions.ExtractArchiveSubdir(archivePath, entry.Path, staging); err != nil {
		if extensions.ArchivePathEmpty(err) {
			return nil, errors.New("PLUGIN_STORE_PACKAGE_MISSING")
		}
		return nil, err
	}
	// A store install tracks its publishing source so plugin.check/update can
	// answer "is there a newer commit". The synthesis is resolved against the
	// exact commit the archive was downloaded at, never the moving ref.
	if err = pinStoreUpstream(ctx, staging, store, entry); err != nil {
		return nil, err
	}
	return m.Install(ctx, staging, contracts.CommandNamespaces())
}

// pinStoreUpstream writes the store tracking fields into the staged manifest.
// A manifest that already pins a complete upstream (repo, path, ref and a
// full commit) stays authoritative because the publisher controls what it
// ships; any other case is completed or corrected from the index entry and
// the store itself. ref is always the moving branch — never a commit SHA —
// because update detection polls it for newer commits. commit is the exact
// commit the package was installed at: the index pin when it is a full SHA,
// otherwise the newest commit on the tracked ref at install time.
func pinStoreUpstream(ctx context.Context, staging string, store *extensions.Store, entry extensions.StoreEntry) error {
	manifestPath := filepath.Join(staging, "plugin.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return errors.New("PLUGIN_MANIFEST_INVALID")
	}
	if upstream, ok := manifest["upstream"].(map[string]any); ok && commitSHAString(upstream["commit"]) {
		return nil
	}

	// The tracked ref is the moving branch update detection polls. An index
	// ref names it; otherwise the index itself is published at HEAD, so the
	// repository default branch is what the install tracked. A commit SHA in
	// entry.Commit never becomes ref: polling a pinned commit can never move.
	ref := strings.TrimSpace(entry.Ref)
	if ref == "" {
		ref = "HEAD"
	}

	// The installed commit is exact: the index pin when it is a full SHA,
	// otherwise whatever the tracked ref newest commit is right now, because
	// the archive download resolved that same ref. A non-full-SHA index pin
	// (a short SHA) is honored for the download but cannot be represented as
	// upstream.commit, which requires the full form; resolving the branch tip
	// would record a commit the package was not built from, so in that one
	// case no upstream is synthesized rather than a wrong one.
	commit := ""
	if commitSHAString(entry.Commit) {
		commit = entry.Commit
	} else {
		if entry.Commit != "" {
			return nil
		}
		sha, _, _, err := store.LastCommit(ctx, entry.Path, ref)
		if err != nil {
			return err
		}
		commit = sha
	}

	manifest["upstream"] = map[string]any{
		"repo":   store.Project(),
		"path":   entry.Path,
		"ref":    ref,
		"commit": commit,
	}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath, append(encoded, '\n'), 0600)
}

// commitSHAString reports whether a value is a full lowercase commit SHA,
// the only form upstream.commit accepts.
func commitSHAString(value any) bool {
	text, ok := value.(string)
	if !ok || len(text) != 40 {
		return false
	}
	for _, char := range text {
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}
