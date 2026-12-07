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

func (s *Server) pluginInstall(ctx context.Context, m extensions.Manager, x map[string]any) (any, error) {
	source := str(x, "source")
	if source != "" {
		return m.Install(ctx, source, contracts.CommandNamespaces())
	}
	return nil, errors.New("PLUGIN_INSTALL_PARAMS_INVALID")
}
