package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/envvars"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/netplane"
)

func (s *Server) environmentOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	switch r.Method {
	case "env.get":
		return s.environmentGet(ctx, r.WorkspaceID)
	case "env.set":
		return s.environmentSet(ctx, r)
	case "env.hosts":
		return s.environmentHosts(ctx, r)
	}
	return nil, errors.New("UNKNOWN_METHOD")
}

func (s *Server) environmentPlugins() ([]extensions.Installed, error) {
	return (extensions.Manager{Root: s.Store.Root, Kind: "cli"}).List()
}

func (s *Server) environmentGet(ctx context.Context, workspace string) (contracts.NetworkEnvironmentStatus, error) {
	w, err := s.workspace(ctx, workspace)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	plugins, err := s.environmentPlugins()
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	return environmentStatus(w, plugins), nil
}

func (s *Server) environmentSet(ctx context.Context, r contracts.APIRequest) (contracts.NetworkEnvironmentStatus, error) {
	if raw, exists := r.Params["upstreamCAs"]; exists {
		if str(r.Params, "environment") != "" {
			return contracts.NetworkEnvironmentStatus{}, errors.New("NETWORK_ENVIRONMENT_SETTING_AMBIGUOUS")
		}
		paths, err := decodeParams[[]string](raw)
		if err != nil {
			return contracts.NetworkEnvironmentStatus{}, err
		}
		s.mutation.Lock()
		defer s.mutation.Unlock()
		w, err := s.workspace(ctx, r.WorkspaceID)
		if err != nil {
			return contracts.NetworkEnvironmentStatus{}, err
		}
		environment := contracts.NetworkEnvironment{}
		if w.NetworkEnvironment != nil {
			environment = *w.NetworkEnvironment
		}
		environment.UpstreamCAs = paths
		w.NetworkEnvironment = &environment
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
		plugins, err := s.environmentPlugins()
		if err != nil {
			return contracts.NetworkEnvironmentStatus{}, err
		}
		return environmentStatus(w, plugins), nil
	}
	environment := str(r.Params, "environment")
	if environment == "" {
		return contracts.NetworkEnvironmentStatus{}, errors.New("NETWORK_ENVIRONMENT_VALUE_REQUIRED")
	}
	plugins, err := s.environmentPlugins()
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	w, err := s.workspace(ctx, r.WorkspaceID)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	pluginID := str(r.Params, "pluginId")
	if pluginID == "" {
		pluginID = w.NetworkEnvironmentSelection.PluginID
	}
	var selected *extensions.Installed
	for index := range plugins {
		plugin := &plugins[index]
		if !plugin.Enabled || plugin.Environment == nil {
			continue
		}
		if pluginID != "" && plugin.ID != pluginID {
			continue
		}
		selected = plugin
		break
	}
	if selected == nil {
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
	manager := extensions.Manager{Root: s.Store.Root, Kind: "cli"}
	service := &envvars.Service{Store: s.Store}
	workspaceID := r.WorkspaceID
	manager.Env = func(ctx context.Context) (map[string]string, error) {
		return service.Resolve(ctx, workspaceID)
	}
	_, output, err := manager.RunCommand(ctx, selected.ID, selected.Version, selected.Environment.Command, payload)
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
	selection := contracts.NetworkEnvironmentSelection{PluginID: selected.ID, Environment: environment, Color: str(r.Params, "color"), Overrides: overrides}
	s.mutation.Lock()
	defer s.mutation.Unlock()
	w.NetworkEnvironment = &value
	w.NetworkEnvironmentSelection = selection
	hosts := mergeCaptureHosts(w.CaptureHosts, selected.Environment.CaptureHosts)
	if err := netplane.ValidateCaptureHosts(hosts); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	w.CaptureHosts = hosts
	if err := validateWorkspace(w); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	if err := s.Store.Put(ctx, "workspace", w.WorkspaceID, w.WorkspaceID, w); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	if _, err := s.Net.ApplyEnvironment(ctx, r.WorkspaceID); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	if err := s.Net.SetCaptureHosts(ctx, w.WorkspaceID, w.CaptureHosts); err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	w, err = s.workspace(ctx, r.WorkspaceID)
	if err != nil {
		return contracts.NetworkEnvironmentStatus{}, err
	}
	return environmentStatus(w, plugins), nil
}

// mergeCaptureHosts merges plugin-declared capture hosts into the workspace
// allowlist, keeping the user's existing entries and de-duplicating by
// case-insensitive host.
func mergeCaptureHosts(existing, plugin []string) []string {
	seen := map[string]bool{}
	out := append([]string{}, existing...)
	for _, host := range existing {
		seen[strings.ToLower(host)] = true
	}
	for _, host := range plugin {
		key := strings.ToLower(host)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, host)
	}
	return out
}

func (s *Server) environmentHosts(ctx context.Context, r contracts.APIRequest) ([]string, error) {
	if r.Params["hosts"] == nil {
		w, err := s.workspace(ctx, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		return append([]string{}, w.CaptureHosts...), nil
	}
	hosts, err := decodeParams[[]string](r.Params["hosts"])
	if err != nil {
		return nil, err
	}
	if err := netplane.ValidateCaptureHosts(hosts); err != nil {
		return nil, err
	}
	s.mutation.Lock()
	defer s.mutation.Unlock()
	w, err := s.workspace(ctx, r.WorkspaceID)
	if err != nil {
		return nil, err
	}
	w.CaptureHosts = hosts
	if err := validateWorkspace(w); err != nil {
		return nil, err
	}
	if err := s.Store.Put(ctx, "workspace", w.WorkspaceID, w.WorkspaceID, w); err != nil {
		return nil, err
	}
	if err := s.Net.SetCaptureHosts(ctx, w.WorkspaceID, w.CaptureHosts); err != nil {
		return nil, err
	}
	return append([]string{}, hosts...), nil
}

func environmentStatus(w contracts.Workspace, plugins []extensions.Installed) contracts.NetworkEnvironmentStatus {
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
