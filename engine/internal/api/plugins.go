package api

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
)

func (s *Server) pluginOperation(ctx context.Context, r contracts.APIRequest) (any, error) {
	m := extensions.Manager{Root: s.Store.Root}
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
	}
	return nil, errors.New("UNKNOWN_METHOD")
}
