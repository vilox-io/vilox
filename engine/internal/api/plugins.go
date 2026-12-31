package api

import (
	"context"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/envvars"
	"github.com/vilox-io/vilox/engine/internal/extensions"
	"github.com/vilox-io/vilox/engine/internal/orchestrator"
)

func (s *Server) workspaceExtensions(workspace string) extensions.Manager {
	manager := extensions.Manager{WorkspaceID: workspace, Root: s.Store.Root, WorkspaceStore: s.Store, Resources: s.Resources}
	if workspace != "" {
		manager.Env = func(ctx context.Context) (map[string]string, error) {
			return (&envvars.Service{Store: s.Store}).Resolve(ctx, workspace)
		}
	}
	return manager
}

func (s *Server) pluginRPC(ctx context.Context, r contracts.APIRequest) (any, error) {
	m := s.workspaceExtensions(r.WorkspaceID)
	x := r.Params
	switch r.Method {
	case "plugin.providers":
		selection, err := m.WorkspaceSelection(ctx, r.WorkspaceID)
		return append([]contracts.ProviderChoice{}, selection.Providers...), err
	case "plugin.select":
		parameters, _ := x["parameters"].(map[string]any)
		return m.SelectProvider(ctx, r.WorkspaceID, contracts.ProviderChoice{ID: str(x, "id"), PluginID: str(x, "pluginId"), Parameters: parameters})
	case "plugin.list":
		return m.ListForScope(ctx, r.WorkspaceID)
	case "plugin.install":
		return s.pluginInstall(ctx, m, x)
	case "plugin.enable":
		return m.EnableForWorkspace(ctx, str(x, "pluginId"), boolean(x, "enabled"))
	case "plugin.remove":
		err := m.RemoveForWorkspace(ctx, str(x, "pluginId"))
		return map[string]any{"removed": err == nil}, err
	case "plugin.account.list":
		return m.Accounts(ctx, r.WorkspaceID, str(x, "pluginId"))
	case "plugin.account.save":
		values, err := decodeParams[map[string]string](x["values"])
		if err != nil {
			return nil, err
		}
		return m.SaveAccount(ctx, r.WorkspaceID, str(x, "pluginId"), str(x, "accountId"), str(x, "name"), values)
	case "plugin.account.bind":
		return m.BindAccount(ctx, r.WorkspaceID, str(x, "pluginId"), str(x, "accountId"))
	case "plugin.account.remove":
		err := m.RemoveAccount(ctx, r.WorkspaceID, str(x, "pluginId"), str(x, "accountId"))
		return map[string]bool{"removed": err == nil}, err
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
	if strings.TrimSpace(workspaceID) == "" {
		return nil, errors.New("WORKSPACE_REQUIRED")
	}
	selection, err := m.WorkspaceSelection(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	plugin, err := m.SelectedPlugin(selection, str(x, "pluginId"))
	if err != nil {
		return nil, err
	}
	if !plugin.Enabled {
		return nil, errors.New("PLUGIN_DISABLED")
	}
	for _, action := range plugin.Actions {
		if action.ID == str(x, "action") {
			return s.invokeAction(ctx, m.Executor(), workspaceID, selection, plugin, action, x)
		}
	}
	return nil, errors.New("PLUGIN_ACTION_NOT_FOUND")
}

// invokeAction runs one action with schema validation on both sides,
// using the same resource binding rules as case execution.
func (s *Server) invokeAction(ctx context.Context, runtime extensions.Executor, workspaceID string, selection extensions.WorkspaceSelection, plugin extensions.Installed, action extensions.Action, params map[string]any) (any, error) {
	if expected := str(params, "expectedVersion"); expected != "" && expected != plugin.Version {
		return nil, errors.New("PLUGIN_ACTION_VERSION_CHANGED")
	}
	if err := action.CheckGuard(boolean(params, "confirm")); err != nil {
		return nil, err
	}
	if action.Guard == "confirm" && str(params, "expectedVersion") == "" {
		return nil, errors.New("PLUGIN_ACTION_VERSION_REQUIRED")
	}
	input := map[string]any{}
	if params["input"] != nil {
		decoded, err := decodeParams[map[string]any](params["input"])
		if err != nil {
			return nil, errors.New("PLUGIN_ACTION_INPUT_INVALID")
		}
		input = decoded
	}
	var app contracts.RunApp
	if params["app"] != nil {
		decoded, err := decodeParams[contracts.RunApp](params["app"])
		if err != nil {
			return nil, errors.New("PLUGIN_APP_INVALID")
		}
		app = decoded
	}
	declaresDevice := action.DeclaresDevice()
	hasEndpoints := len(action.DeviceEndpoints) > 0
	appID := str(params, "appId")
	var device contracts.Device
	if declaresDevice || hasEndpoints {
		deviceID := str(params, "deviceId")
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
	}
	var bindings *contracts.RunBindings
	if len(action.ResourceInputs) > 0 {
		prepared, err := s.Orchestrator.PrepareActionResourceBindings(ctx, workspaceID, selection, app, plugin, action, input)
		if err != nil {
			return nil, err
		}
		bindings = &prepared
	}
	return s.Orchestrator.InvokePluginAction(ctx, runtime, plugin, action, input, device, appID, bindings)
}

func (s *Server) pluginInstall(ctx context.Context, m extensions.Manager, x map[string]any) (any, error) {
	source := str(x, "source")
	if source != "" {
		return m.InstallForWorkspace(ctx, source, contracts.CommandNamespaces())
	}
	return nil, errors.New("PLUGIN_INSTALL_PARAMS_INVALID")
}
