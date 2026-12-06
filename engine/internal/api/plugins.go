package api

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/envvars"
	"dev.vilox/engine/internal/extensions"
)

func (s *Server) pluginOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	m := extensions.Manager{Root: s.Store.Root}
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
		return m.Install(ctx, str(x, "source"), contracts.CommandNamespaces())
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
	case "plugin.sources":
		return s.pluginSources(ctx, m, r)
	case "plugin.installLocal":
		return s.pluginInstallLocal(ctx, m, x)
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
			input := map[string]any{}
			if raw := x["input"]; raw != nil {
				if input, err = decodeParams[map[string]any](raw); err != nil {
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
		return nil, errors.New("PLUGIN_OPERATION_NOT_FOUND")
	}
	return nil, errors.New("PLUGIN_NOT_FOUND")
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

// pluginSources answers the store page's whole question in one call: what is
// published where, what is installed, what has an update, which credentials
// are missing. It is internal until the contract grows a schema entry.
func (s *Server) pluginSources(ctx context.Context, m extensions.Manager, r contracts.APIRequest) (any, error) {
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

// pluginInstallLocal installs one entry of the configured local source by
// plugin ID, resolving the package path inside the source root. The package
// then goes through the exact validation any installed package goes through.
func (s *Server) pluginInstallLocal(ctx context.Context, m extensions.Manager, x map[string]any) (any, error) {
	source := extensions.LocalSourceFromEnv()
	if source == nil || source.Root == "" {
		return nil, errors.New("PLUGIN_SOURCE_NOT_CONFIGURED")
	}
	index, err := source.Index()
	if err != nil {
		return nil, err
	}
	pluginID := str(x, "pluginId")
	for _, entry := range index {
		if entry.ID != pluginID {
			continue
		}
		path, err := source.PackagePath(entry)
		if err != nil {
			return nil, err
		}
		return m.Install(ctx, path, contracts.CommandNamespaces())
	}
	return nil, errors.New("PLUGIN_NOT_IN_SOURCE")
}
