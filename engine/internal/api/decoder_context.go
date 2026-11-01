package api

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/store"
)

// Decoder contexts are immutable, workspace-owned inputs. The caller selects a
// context explicitly; neither the host nor a plugin may select a latest schema.
func (s *Server) createDecoderContext(ctx context.Context, r contracts.APIRequest) (any, error) {
	configuration, err := json.Marshal(r.Params["configuration"])
	if err != nil {
		return nil, err
	}
	plugin, version, decoder := str(r.Params, "pluginId"), str(r.Params, "pluginVersion"), str(r.Params, "decoderId")
	if _, err = (extensions.Manager{Root: s.Store.Root, Kind: "cli"}).ValidateDecoderContext(plugin, version, decoder, configuration); err != nil {
		return nil, err
	}
	value := contracts.NetworkDecoderContext{ContextID: store.ID("decoder_context"), WorkspaceID: r.WorkspaceID, PluginID: plugin, PluginVersion: version, DecoderID: decoder, Hash: digest.Hash(configuration)}
	_, release, err := s.Evidence.PutStagePinned(ctx, r.WorkspaceID, []evidence.StageWrite{{Kind: "network_decoder_context", Body: configuration}}, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		value.EvidenceID = items[0].EvidenceID
		return []store.Doc{{Kind: "network_decoder_context", ID: value.ContextID, Workspace: r.WorkspaceID, Value: value, CreateOnly: true}}, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return ownedResponse{value: value, release: release}, nil
}
func (s *Server) listDecoderContexts(ctx context.Context, workspace string) ([]contracts.NetworkDecoderContext, error) {
	rows, err := s.Store.List(ctx, "network_decoder_context", workspace)
	if err != nil {
		return nil, err
	}
	values := []contracts.NetworkDecoderContext{}
	for _, row := range rows {
		var item contracts.NetworkDecoderContext
		if err = json.Unmarshal(row, &item); err != nil {
			return nil, err
		}
		if item.WorkspaceID != workspace {
			return nil, errors.New("FORBIDDEN")
		}
		values = append(values, item)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].ContextID < values[j].ContextID })
	return values, nil
}
func (s *Server) decoderContext(ctx context.Context, workspace, id, plugin, version, decoder string) ([]byte, func(), error) {
	if id == "" {
		return nil, func() {}, nil
	}
	var value contracts.NetworkDecoderContext
	if _, err := s.Store.GetInWorkspace(ctx, "network_decoder_context", id, workspace, &value); err != nil {
		return nil, nil, err
	}
	if value.ContextID != id || value.WorkspaceID != workspace || value.PluginID != plugin || value.PluginVersion != version || value.DecoderID != decoder {
		return nil, nil, errors.New("NETWORK_DECODER_CONTEXT_SCOPE_MISMATCH")
	}
	body, item, release, err := s.Evidence.ReadOwned(ctx, value.EvidenceID, workspace)
	if err != nil {
		return nil, nil, err
	}
	if item.Kind != "network_decoder_context" || item.Truncated || item.Hash != value.Hash || digest.Hash(body) != value.Hash {
		release()
		return nil, nil, errors.New("NETWORK_DECODER_CONTEXT_HASH_MISMATCH")
	}
	return body, release, nil
}

func (s *Server) deleteDecoderContext(ctx context.Context, workspace, id string) (any, error) {
	var value contracts.NetworkDecoderContext
	rev, err := s.Store.GetInWorkspace(ctx, "network_decoder_context", id, workspace, &value)
	if err != nil {
		return nil, err
	}
	if value.ContextID != id || value.WorkspaceID != workspace {
		return nil, errors.New("FORBIDDEN")
	}
	err = s.Store.Batch(ctx, []store.Doc{{Kind: "network_decoder_context", ID: id, Workspace: workspace, Expected: &rev, Delete: true}}, "network.decoder_context_deleted", id, nil)
	return map[string]any{"deleted": err == nil}, err
}
