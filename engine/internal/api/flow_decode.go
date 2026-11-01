package api

import (
	"context"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/flowdecode"
)

func (s *Server) DecoderCatalog(ctx context.Context) ([]contracts.NetworkDecoder, error) {
	plugins, err := (extensions.Manager{Root: s.Store.Root, Kind: "cli"}).List()
	if err != nil {
		return nil, err
	}
	result := []contracts.NetworkDecoder{}
	for _, plugin := range plugins {
		for _, decoder := range plugin.Decoders {
			title := decoder.Command
			for _, command := range plugin.Commands {
				if command.Name == decoder.Command && command.Description != "" {
					title = command.Description
				}
			}
			result = append(result, contracts.NetworkDecoder{PluginID: plugin.ID, PluginName: plugin.Name, PluginVersion: plugin.Version, DecoderID: decoder.ID, Title: title, Enabled: plugin.Enabled, Problem: plugin.Problem, Streaming: decoder.StreamCommand != ""})
		}
	}
	return result, nil
}

func (s *Server) decodeNetworkFlow(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if err := p.Require("view", r.WorkspaceID, false); err != nil {
		return nil, err
	}
	configuration, contextRelease, err := s.decoderContext(ctx, r.WorkspaceID, str(r.Params, "contextId"), str(r.Params, "pluginId"), str(r.Params, "pluginVersion"), str(r.Params, "decoderId"))
	if err != nil {
		return nil, err
	}
	defer contextRelease()
	value, release, err := (flowdecode.Service{Store: s.Store, Evidence: s.Evidence}).Decode(ctx, r.WorkspaceID, str(r.Params, "flowId"), str(r.Params, "pluginId"), str(r.Params, "pluginVersion"), str(r.Params, "decoderId"), p.ID, configuration)
	if err != nil {
		return nil, err
	}
	return ownedResponse{value: value, release: release}, nil
}
