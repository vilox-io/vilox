package flowdecode

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/extensions"
	"dev.vilox/engine/internal/store"
)

type Service struct {
	Store    *store.Store
	Evidence *evidence.Store
}

// Decode materializes only host-owned Flow references. No caller can
// supply a payload, command, entrypoint, descriptor or alternative flow object.
func (s Service) Decode(ctx context.Context, workspace, flowID, pluginID, version, decoderID, actorID string, configuration []byte) (result contracts.NetworkFlowDecodeResult, release func(), err error) {
	var flow contracts.Flow
	flowRevision, err := s.Store.GetInWorkspace(ctx, "flow", flowID, workspace, &flow)
	if err != nil {
		return result, nil, err
	}
	if flow.FlowID != flowID {
		return result, nil, errors.New("NETWORK_DECODER_FLOW_ID_MISMATCH")
	}
	flowBytes, err := json.Marshal(flow)
	if err != nil {
		return result, nil, err
	}
	inputBytes := len(flowBytes) + len(`{"flow":,"payloads":{}}`)
	if inputBytes > contracts.RPCRequestBytes {
		return result, nil, errors.New("PLUGIN_DECODER_INPUT_TOO_LARGE")
	}
	payloads := map[string][]byte{}
	sources := []contracts.EvidenceItem{}
	refs := map[string]struct{ kind, hash, size string }{}
	complete := flow.Lifecycle == "closed" && !flow.Incomplete && !flow.Truncated
	for _, item := range []struct {
		ref, kind, hash, size string
		complete              bool
	}{
		{flow.RequestBodyRef, "request_body", flow.RequestHash, flow.RequestSize, complete || flow.RequestComplete},
		{flow.ResponseBodyRef, "response_body", flow.ResponseHash, flow.ResponseSize, complete},
		{flow.RequestDecodedBodyRef, "decoded_request_body", "", "", complete || flow.RequestComplete},
		{flow.ResponseDecodedBodyRef, "decoded_response_body", "", "", complete},
		{flow.ForwardedRequestBodyRef, "forwarded_request_body", flow.ForwardedRequestHash, flow.ForwardedRequestSize, complete},
		{flow.DeliveredResponseBodyRef, "delivered_response_body", flow.DeliveredResponseHash, flow.DeliveredResponseSize, complete},
	} {
		// A committed upload can be decoded while its response is still open
		// or interrupted. Request evidence retains its own integrity checks.
		if item.complete && item.ref != "" {
			if previous, exists := refs[item.ref]; exists && previous.kind != item.kind {
				return result, nil, errors.New("NETWORK_DECODER_EVIDENCE_IDENTITY_MISMATCH")
			}
			refs[item.ref] = struct{ kind, hash, size string }{item.kind, item.hash, item.size}
		}
	}
	keys := make([]string, 0, len(refs))
	for ref := range refs {
		keys = append(keys, ref)
	}
	sort.Strings(keys)
	for _, ref := range keys {
		expected := refs[ref]
		body, item, release, err := s.Evidence.ReadOwned(ctx, ref, workspace)
		if err != nil {
			return result, nil, err
		}
		defer release()
		if item.Truncated || item.Kind != expected.kind || item.FlowID != "" && item.FlowID != flow.FlowID || item.BindingID != "" && item.BindingID != flow.BindingID ||
			expected.hash != "" && item.Hash != expected.hash || expected.size != "" && item.Size != expected.size {
			return result, nil, errors.New("NETWORK_DECODER_EVIDENCE_IDENTITY_MISMATCH")
		}
		keyJSON, _ := json.Marshal(ref)
		inputBytes += len(keyJSON) + base64.StdEncoding.EncodedLen(len(body)) + len(`:""`)
		if len(payloads) != 0 {
			inputBytes++ // JSON member separator.
		}
		if inputBytes > contracts.RPCRequestBytes {
			return result, nil, errors.New("PLUGIN_DECODER_INPUT_TOO_LARGE")
		}
		payloads[ref], sources = body, append(sources, item)
	}
	input, err := json.Marshal(map[string]any{"flow": flow, "payloads": payloads})
	if err != nil {
		return result, nil, err
	}
	plugin, output, err := (extensions.Manager{Root: s.Store.Root, Kind: "cli"}).Decode(ctx, pluginID, version, decoderID, input, configuration)
	if err != nil {
		return result, nil, err
	}
	if err := contracts.Validate("FlowDecodeOutput", output); err != nil {
		return result, nil, errors.New("PLUGIN_DECODER_OUTPUT_INVALID")
	}
	encoded, err := json.Marshal(output)
	if err != nil {
		return result, nil, err
	}
	var decoded contracts.FlowDecodeOutput
	reader := json.NewDecoder(bytes.NewReader(encoded))
	reader.UseNumber()
	if err := reader.Decode(&decoded); err != nil || decoded.FlowID != flow.FlowID {
		return result, nil, errors.New("PLUGIN_DECODER_FLOW_ID_MISMATCH")
	}
	for _, section := range decoded.Sections {
		for _, ref := range section.EvidenceIDs {
			if _, belongs := refs[ref]; !belongs {
				return result, nil, errors.New("PLUGIN_DECODER_FOREIGN_EVIDENCE")
			}
		}
	}
	// Arbitrary decoder JSON may contain numbers outside a client's numeric
	// range. Carry the original JSON text across RPC; the sealed artifact below
	// retains the same typed output and source evidence.
	result = contracts.NetworkFlowDecodeResult{PluginID: plugin.ID, PluginVersion: plugin.Version, DecoderID: decoderID, OutputJSON: string(encoded)}
	// Account for the actual result plus the same outer RPC shape before writing
	// a persistent artifact. Evidence IDs have this fixed host-generated length.
	result.EvidenceID = "ev_" + strings.Repeat("0", 32)
	response, err := json.Marshal(contracts.APIResponse{Result: result, AsOf: strconv.FormatInt(1<<63-1, 10)})
	if err != nil || len(response) > contracts.RPCResponseBytes {
		return result, nil, errors.New("PLUGIN_DECODER_OUTPUT_TOO_LARGE")
	}
	manifestBytes, err := json.Marshal(plugin.Manifest)
	if err != nil {
		return result, nil, err
	}
	artifact, err := json.Marshal(map[string]any{
		"pluginId": plugin.ID, "pluginVersion": plugin.Version, "pluginManifestHash": digest.Hash(manifestBytes), "decoderId": decoderID,
		"workspaceId": workspace, "actorId": actorID, "flow": flow, "flowRevision": strconv.FormatInt(flowRevision, 10), "sourceEvidence": sources, "output": decoded,
		"contextHash": digest.Hash(configuration), "context": json.RawMessage(configuration),
	})
	if err != nil || len(artifact) > contracts.RPCResponseBytes {
		return result, nil, errors.New("PLUGIN_DECODER_OUTPUT_TOO_LARGE")
	}
	items, release, err := s.Evidence.PutStagePinned(ctx, workspace, []evidence.StageWrite{{Kind: "network_decode", Body: artifact}}, func(items []contracts.EvidenceItem) ([]store.Doc, []store.EventData, error) {
		item := items[0]
		return []store.Doc{{Kind: "network_decode", ID: item.EvidenceID, Workspace: workspace, Value: map[string]any{"evidenceId": item.EvidenceID, "flowId": flow.FlowID, "pluginId": plugin.ID, "pluginVersion": plugin.Version, "decoderId": decoderID, "sourceEvidenceIds": keys}}}, nil, nil
	})
	if err != nil {
		return result, nil, err
	}
	result.EvidenceID = items[0].EvidenceID
	return result, release, nil
}
