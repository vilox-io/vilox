package api

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane"
)

func (s *Server) environmentPlugins() ([]extensions.Installed, error) {
	return (extensions.Manager{Root: s.Store.Root, Kind: "cli"}).List()
}

func (s *Server) networkEnvironmentGet(ctx context.Context, workspace string) (contracts.NetworkEnvironmentStatus, error) {
	w, err := s.workspace(ctx, workspace)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	plugins, err := s.environmentPlugins()
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	return networkEnvironmentStatus(w, plugins), nil
}

func (s *Server) networkEnvironmentSet(ctx context.Context, r contracts.APIRequest) (contracts.NetworkEnvironmentStatus, error) {
	pluginID, environment := str(r.Params, "pluginId"), str(r.Params, "environment")
	if pluginID == "" || environment == "" {
		return contracts.NetworkEnvironmentStatus{}, errors.New("NETWORK_ENVIRONMENT_PLUGIN_AND_VALUE_REQUIRED")
	}
	plugins, err := s.environmentPlugins()
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	var selected *extensions.Installed
	for index := range plugins {
		if plugins[index].ID == pluginID && plugins[index].Enabled {
			selected = &plugins[index]
			break
		}
	}
	if selected == nil || selected.Environment == nil {
		return contracts.NetworkEnvironmentStatus{}, errors.New("NETWORK_ENVIRONMENT_PLUGIN_UNAVAILABLE")
	}
	option := false
	for _, value := range selected.Environment.Options {
		if value == environment {
			option = true
			break
		}
	}
	if !option {
		return contracts.NetworkEnvironmentStatus{}, errors.New("NETWORK_ENVIRONMENT_VALUE_UNSUPPORTED")
	}
	input := map[string]any{"environment": environment}
	if r.Params["color"] != nil {
		input["color"] = str(r.Params, "color")
	}
	var overrides map[string]string
	if r.Params["overrides"] != nil {
		overrides, err = decodeParams[map[string]string](r.Params["overrides"])
		if err != nil {
			return contracts.NetworkEnvironmentStatus{}, err
		}
		input["overrides"] = overrides
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	_, output, err := (extensions.Manager{Root: s.Store.Root, Kind: "cli"}).RunCommand(ctx, pluginID, selected.Version, selected.Environment.Command, payload)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	raw, err := json.Marshal(output["networkEnvironment"])
	if err != nil || output["networkEnvironment"] == nil {
		return contracts.NetworkEnvironmentStatus{}, errors.New("PLUGIN_ENVIRONMENT_OUTPUT_INVALID")
	}
	var value contracts.NetworkEnvironment
	if err := contracts.DecodeJSON(raw, &value); err != nil || netplane.ValidateNetworkEnvironment(value) != nil {
		return contracts.NetworkEnvironmentStatus{}, errors.New("PLUGIN_ENVIRONMENT_OUTPUT_INVALID")
	}
	selection := contracts.NetworkEnvironmentSelection{PluginID: pluginID, Environment: environment, Color: str(r.Params, "color"), Overrides: overrides}
	s.mutation.Lock()
	defer s.mutation.Unlock()
	w, err := s.workspace(ctx, r.WorkspaceID)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	w.NetworkEnvironment = &value
	w.NetworkEnvironmentSelection = selection
	if err := validateWorkspace(w); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	if err := s.Store.Put(ctx, "workspace", w.WorkspaceID, w.WorkspaceID, w); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	if _, err := s.Net.ApplyEnvironment(ctx, r.WorkspaceID); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	w, err = s.workspace(ctx, r.WorkspaceID)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	return networkEnvironmentStatus(w, plugins), nil
}

func (s *Server) networkEnvironmentClear(ctx context.Context, workspace string) (contracts.NetworkEnvironmentStatus, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	w, err := s.workspace(ctx, workspace)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	w.NetworkEnvironment = nil
	w.NetworkEnvironmentSelection = contracts.NetworkEnvironmentSelection{}
	if err := validateWorkspace(w); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	if err := s.Store.Put(ctx, "workspace", w.WorkspaceID, w.WorkspaceID, w); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	if _, err := s.Net.ApplyEnvironment(ctx, workspace); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	plugins, err := s.environmentPlugins()
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	w, err = s.workspace(ctx, workspace)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	return networkEnvironmentStatus(w, plugins), nil
}

func networkEnvironmentStatus(w contracts.Workspace, plugins []extensions.Installed) contracts.NetworkEnvironmentStatus {
	status := contracts.NetworkEnvironmentStatus{Options: []contracts.NetworkEnvironmentOption{}, SuggestedCaptureHosts: []string{}, NetworkEnvironment: w.NetworkEnvironment}
	selection := w.NetworkEnvironmentSelection
	status.PluginID, status.Environment, status.Color, status.Overrides = selection.PluginID, selection.Environment, selection.Color, selection.Overrides
	for _, plugin := range plugins {
		if !plugin.Enabled || plugin.Environment == nil {
			continue
		}
		status.Options = append(status.Options, contracts.NetworkEnvironmentOption{PluginID: plugin.ID, Values: append([]string{}, plugin.Environment.Options...)})
		if plugin.ID == selection.PluginID {
			status.SuggestedCaptureHosts = append(status.SuggestedCaptureHosts, plugin.Environment.CaptureHosts...)
		}
	}
	return status
}
