package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/deviceendpoint"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
)

func (s *Server) pluginRPC(ctx context.Context, r contracts.APIRequest) (any, error) {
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
		return m.ListForScope(ctx, r.WorkspaceID)
	case "plugin.install":
		return s.pluginInstall(ctx, m, x)
	case "plugin.enable":
		return m.Enable(str(x, "pluginId"), boolean(x, "enabled"))
	case "plugin.remove":
		err := m.Remove(str(x, "pluginId"))
		return map[string]any{"removed": err == nil}, err
	case "plugin.settings.get":
		return m.ReadSettings(ctx, r.WorkspaceID, str(x, "pluginId"))
	case "plugin.settings.set":
		values, err := decodeParams[map[string]string](x["values"])
		if err != nil {
			return nil, err
		}
		return m.SetSettings(ctx, r.WorkspaceID, str(x, "pluginId"), values)
	case "plugin.invoke":
		return s.pluginInvoke(ctx, m, r.WorkspaceID, x)
	}
	return nil, errors.New("UNKNOWN_METHOD")
}

// pluginInvoke routes one action of a plugin: input is
// validated against the action's declared input schema, the command runs
// as any declared plugin command does, and output is validated against the
// declared output schema. The CLI <platform> projection is a thin argv
// rewrite onto this method.
func (s *Server) pluginInvoke(ctx context.Context, m extensions.Manager, workspaceID string, x map[string]any) (any, error) {
	plugins, err := m.ListForScope(ctx, workspaceID)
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
			return s.invokeAction(ctx, m, workspaceID, plugin, action, x)
		}
		return nil, errors.New("PLUGIN_ACTION_NOT_FOUND")
	}
	return nil, errors.New("PLUGIN_NOT_FOUND")
}

// invokeAction runs one action with schema validation on both sides,
// shared between plugin.invoke and the case-runtime dispatch.
func (s *Server) invokeAction(ctx context.Context, m extensions.Manager, workspaceID string, plugin extensions.Installed, action extensions.Action, params map[string]any) (any, error) {
	input := map[string]any{}
	if params["input"] != nil {
		decoded, err := decodeParams[map[string]any](params["input"])
		if err != nil {
			return nil, errors.New("PLUGIN_ACTION_INPUT_INVALID")
		}
		input = decoded
	}
	declaresDevice := orchestrator.ActionDeclaresDevice(action.Input)
	hasEndpoints := len(action.DeviceEndpoints) > 0
	if hasEndpoints {
		delete(input, "endpoints")
	}

	var lease *deviceendpoint.Lease
	var device contracts.Device
	if declaresDevice || hasEndpoints {
		deviceID, appID := str(params, "deviceId"), str(params, "appId")
		if deviceID == "" {
			return nil, errors.New("DEVICE_ID_REQUIRED")
		}
		if hasEndpoints && workspaceID == "" {
			return nil, errors.New("WORKSPACE_REQUIRED")
		}
		if hasEndpoints && appID == "" {
			return nil, errors.New("APP_ID_REQUIRED")
		}
		release, err := s.Authority.AcquireDevice(deviceID, "plugin:"+plugin.ID)
		if err != nil {
			return nil, err
		}
		defer release()
		device, err = s.Authority.LiveDevice(ctx, deviceID)
		if err != nil {
			return nil, err
		}
		if workspaceID != "" && (hasEndpoints || appID != "") {
			workspace, err := s.workspace(ctx, workspaceID)
			if err != nil {
				return nil, err
			}
			if !orchestrator.WorkspaceAppAuthorized(workspace, device.Platform, device.Kind, appID) {
				return nil, errors.New("APP_NOT_AUTHORIZED")
			}
		}
		if declaresDevice {
			input["device"] = map[string]any{
				"deviceId": device.DeviceID,
				"platform": device.Platform,
				"kind":     device.Kind,
				"appId":    appID,
			}
		}
	}

	if len(action.Input) != 0 {
		var document map[string]any
		if err := json.Unmarshal(action.Input, &document); err != nil {
			return nil, errors.New("PLUGIN_ACTION_SCHEMA_INVALID")
		}
		if err := contracts.ValidateJSONSchema(document, input); err != nil {
			return nil, errors.New("PLUGIN_ACTION_INPUT_INVALID")
		}
	}
	if hasEndpoints {
		var injected map[string]any
		var err error
		lease, injected, err = s.Endpoints.Open(ctx, device, action.DeviceEndpoints)
		if err != nil {
			return nil, err
		}
		input = overlayActionInput(input, injected)
	}

	payload, err := json.Marshal(input)
	if err != nil {
		if lease != nil {
			return nil, errors.Join(err, lease.Close())
		}
		return nil, err
	}
	_, output, err := m.RunCommand(ctx, plugin.ID, plugin.Version, action.Command, payload)
	var cleanupErr error
	if lease != nil {
		cleanupErr = lease.Close()
	}
	if err != nil || cleanupErr != nil {
		return nil, errors.Join(err, cleanupErr)
	}
	if len(action.Output) != 0 {
		var document map[string]any
		if err := json.Unmarshal(action.Output, &document); err != nil {
			return nil, errors.New("PLUGIN_ACTION_SCHEMA_INVALID")
		}
		if err := contracts.ValidateJSONSchema(document, output); err != nil {
			return nil, errors.New("PLUGIN_ACTION_OUTPUT_INVALID")
		}
	}
	return output, nil
}

func overlayActionInput(input map[string]any, system map[string]any) map[string]any {
	merged := make(map[string]any, len(input)+len(system))
	for key, value := range input {
		merged[key] = value
	}
	for key, value := range system {
		merged[key] = value
	}
	return merged
}

func (s *Server) pluginInstall(ctx context.Context, m extensions.Manager, x map[string]any) (any, error) {
	source := str(x, "source")
	if source != "" {
		return m.Install(ctx, source, contracts.CommandNamespaces())
	}
	return nil, errors.New("PLUGIN_INSTALL_PARAMS_INVALID")
}
