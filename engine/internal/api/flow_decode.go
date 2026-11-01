package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/store"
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
			result = append(result, contracts.NetworkDecoder{PluginID: plugin.ID, PluginName: plugin.Name, PluginVersion: plugin.Version, DecoderID: decoder.ID, Title: title, Enabled: plugin.Enabled, Problem: plugin.Problem})
		}
	}
	return result, nil
}

// decodeNetworkFlow materializes only host-owned Flow references. No caller can
// supply a payload, command, entrypoint, descriptor or alternative flow object.
func (s *Server) decodeNetworkFlow(ctx context.Context, p authz.Principal, r contracts.APIRequest) (any, error) {
	if err := p.Require("view", r.WorkspaceID, false); err != nil {
		return nil, err
	}
	var flow contracts.Flow
	flowRevision, err := s.Store.GetInWorkspace(ctx, "flow", str(r.Params, "flowId"), r.WorkspaceID, &flow)
	if err != nil {
		return nil, err
	}
	if flow.FlowID != str(r.Params, "flowId") {
		return nil, errors.New("NETWORK_DECODER_FLOW_ID_MISMATCH")
	}
	flowBytes, err := json.Marshal(flow)
	if err != nil {
		return nil, err
	}
	inputBytes := len(flowBytes) + len(`{"flow":,"payloads":{}}`)
	if inputBytes > contracts.RPCRequestBytes {
		return nil, errors.New("PLUGIN_DECODER_INPUT_TOO_LARGE")
	}
	payloads := map[string][]byte{}
	sources := []contracts.EvidenceItem{}
	refs := map[string]struct{ kind, hash, size string }{}
	if flow.Lifecycle == "closed" && !flow.Incomplete && !flow.Truncated {
		for _, item := range []struct{ ref, kind, hash, size string }{
			{flow.RequestBodyRef, "request_body", flow.RequestHash, flow.RequestSize},
			{flow.ResponseBodyRef, "response_body", flow.ResponseHash, flow.ResponseSize},
			{flow.RequestDecodedBodyRef, "decoded_request_body", "", ""},
			{flow.ResponseDecodedBodyRef, "decoded_response_body", "", ""},
			{flow.ForwardedRequestBodyRef, "forwarded_request_body", flow.ForwardedRequestHash, flow.ForwardedRequestSize},
			{flow.DeliveredResponseBodyRef, "delivered_response_body", flow.DeliveredResponseHash, flow.DeliveredResponseSize},
		} {
			if item.ref != "" {
				if previous, exists := refs[item.ref]; exists && previous.kind != item.kind {
					return nil, errors.New("NETWORK_DECODER_EVIDENCE_IDENTITY_MISMATCH")
				}
				refs[item.ref] = struct{ kind, hash, size string }{item.kind, item.hash, item.size}
			}
		}
	}
	keys := make([]string, 0, len(refs))
	for ref := range refs {
		keys = append(keys, ref)
	}
	sort.Strings(keys)
	for _, ref := range keys {
		expected := refs[ref]
		body, item, release, err := s.Evidence.ReadOwned(ctx, ref, r.WorkspaceID)
		if err != nil {
			return nil, err
		}
		defer release()
		if item.Truncated || item.Kind != expected.kind || item.FlowID != "" && item.FlowID != flow.FlowID || item.BindingID != "" && item.BindingID != flow.BindingID ||
			expected.hash != "" && item.Hash != expected.hash || expected.size != "" && item.Size != expected.size {
			return nil, errors.New("NETWORK_DECODER_EVIDENCE_IDENTITY_MISMATCH")
		}
		keyJSON, _ := json.Marshal(ref)
		inputBytes += len(keyJSON) + base64.StdEncoding.EncodedLen(len(body)) + len(`:""`)
		if len(payloads) != 0 {
			inputBytes++ // JSON member separator.
		}
		if inputBytes > contracts.RPCRequestBytes {
			return nil, errors.New("PLUGIN_DECODER_INPUT_TOO_LARGE")
		}
		payloads[ref], sources = body, append(sources, item)
	}
	input, err := json.Marshal(map[string]any{"flow": flow, "payloads": payloads})
	if err != nil {
		return nil, err
	}
	pluginID, version, decoderID := str(r.Params, "pluginId"), str(r.Params, "pluginVersion"), str(r.Params, "decoderId")
	plugin, output, err := (extensions.Manager{Root: s.Store.Root, Kind: "cli"}).Decode(ctx, pluginID, version, decoderID, input)
	if err != nil {
		return nil, err
	}
	if err := contracts.Validate("FlowDecodeOutput", output); err != nil {
		return nil, errors.New("PLUGIN_DECODER_OUTPUT_INVALID")
	}
	encoded, err := json.Marshal(output)
	if err != nil {
		return nil, err
	}
	var decoded contracts.FlowDecodeOutput
	reader := json.NewDecoder(bytes.NewReader(encoded))
	reader.UseNumber()
	if err := reader.Decode(&decoded); err != nil || decoded.FlowID != flow.FlowID {
		return nil, errors.New("PLUGIN_DECODER_FLOW_ID_MISMATCH")
	}
	for _, section := range decoded.Sections {
		for _, ref := range section.EvidenceIDs {
			if _, belongs := refs[ref]; !belongs {
				return nil, errors.New("PLUGIN_DECODER_FOREIGN_EVIDENCE")
			}
		}
	}
	result := contracts.NetworkFlowDecodeResult{PluginID: plugin.ID, PluginVersion: plugin.Version, DecoderID: decoderID, Output: decoded}
	// Account for the actual result plus the same outer RPC shape before writing
	// a persistent artifact. Evidence IDs have this fixed host-generated length.
	result.EvidenceID = "ev_" + strings.Repeat("0", 32)
	response, err := json.Marshal(contracts.APIResponse{Result: result, AsOf: strconv.FormatInt(1<<63-1, 10)})
	if err != nil || len(response) > contracts.RPCResponseBytes {
		return nil, errors.New("PLUGIN_DECODER_OUTPUT_TOO_LARGE")
	}
	manifestBytes, err := json.Marshal(plugin.Manifest)
	if err != nil {
		return nil, err
	}
	artifact, err := json.Marshal(map[string]any{
		"pluginId": plugin.ID, "pluginVersion": plugin.Version, "pluginManifestHash": digest.Hash(manifestBytes), "decoderId": decoderID,
		"workspaceId": r.WorkspaceID, "actorId": p.ID, "flow": flow, "flowRevision": strconv.FormatInt(flowRevision, 10), "sourceEvidence": sources, "output": decoded,
	})
	if err != nil || len(artifact) > contracts.RPCResponseBytes {
		return nil, errors.New("PLUGIN_DECODER_OUTPUT_TOO_LARGE")
	}
	items, release, err := s.Evidence.PutStagePinned(ctx, r.WorkspaceID, []evidence.StageWrite{{Kind: "network_decode", Body: artifact}}, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		item := items[0]
		return []store.Doc{{Kind: "network_decode", ID: item.EvidenceID, Workspace: r.WorkspaceID, Value: map[string]any{"evidenceId": item.EvidenceID, "flowId": flow.FlowID, "pluginId": plugin.ID, "pluginVersion": plugin.Version, "decoderId": decoderID, "sourceEvidenceIds": keys}}}, nil, nil
	})
	if err != nil {
		return nil, err
	}
	result.EvidenceID = items[0].EvidenceID
	return ownedResponse{value: result, release: release}, nil
}
