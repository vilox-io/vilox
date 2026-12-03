package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

func (n *Netplane) DecodeProto(ctx context.Context, workspace, actor string, params contracts.ProtoDecodeParams) (any, error) {
	var flow contracts.Flow
	if _, err := n.DB.GetInWorkspace(ctx, "flow", params.FlowID, workspace, &flow); err != nil {
		return nil, err
	}
	if flow.Lifecycle != "closed" || flow.Incomplete || flow.Truncated {
		return nil, errors.New("PROTO_COMPLETE_FLOW_REQUIRED")
	}
	raw := false
	hash, size, encoding := "", "", ""
	switch params.EvidenceID {
	case "":
		return nil, errors.New("PROTO_BODY_EVIDENCE_REQUIRED")
	case flow.RequestBodyRef:
		raw, hash, size, encoding = true, flow.RequestHash, flow.RequestSize, flow.RequestContentEncoding
	case flow.ResponseBodyRef:
		raw, hash, size, encoding = true, flow.ResponseHash, flow.ResponseSize, flow.ResponseContentEncoding
	case flow.ForwardedRequestBodyRef:
		raw, hash, size, encoding = true, flow.ForwardedRequestHash, flow.ForwardedRequestSize, flow.ForwardedRequestHeaders["Content-Encoding"]
	case flow.DeliveredResponseBodyRef:
		raw, hash, size, encoding = true, flow.DeliveredResponseHash, flow.DeliveredResponseSize, flow.DeliveredResponseHeaders["Content-Encoding"]
	case flow.RequestDecodedBodyRef, flow.ResponseDecodedBodyRef:
	default:
		return nil, errors.New("PROTO_EVIDENCE_NOT_FROM_FLOW")
	}
	if raw && encoding != "" && encoding != "identity" {
		return nil, errors.New("HTTP_DECODED_EVIDENCE_REQUIRED")
	}
	body, metadata, release, err := n.Evidence.ReadOwned(ctx, params.EvidenceID, workspace)
	if err != nil {
		return nil, err
	}
	defer release()
	if raw && (metadata.Hash != hash || metadata.Size != size) {
		return nil, errors.New("PROTO_BODY_IDENTITY_MISMATCH")
	}
	if params.Framed {
		body, err = DecodeUnary(body, params.Encoding)
		if err != nil {
			return nil, err
		}
	} else if params.Encoding != "" && params.Encoding != "identity" {
		return nil, errors.New("PROTO_ENCODING_REQUIRES_FRAME")
	}
	if len(params.SchemaSources) == 0 && len(params.SchemaRoots) == 0 && params.SchemaDescriptorBase64 == "" {
		current, err := n.descriptorForMessage(ctx, params.MessageType)
		if err != nil {
			return nil, err
		}
		if current == "" {
			return nil, errors.New("PROTO_DESCRIPTOR_MESSAGE_NOT_FOUND")
		}
		params.SchemaDescriptorBase64 = current
	}
	charge := schemaBytes(params.SchemaSources, params.SchemaRoots, params.SchemaDescriptorBase64)
	if !n.ruleMemory.acquire(workspace, charge) {
		return nil, errRuleMemory
	}
	defer n.ruleMemory.release(workspace, charge)
	schemas, err := LoadProto(ctx, params.SchemaSources, params.SchemaRoots, params.SchemaDescriptorBase64)
	if err != nil {
		return nil, err
	}
	decoded, err := schemas.ToJSON(params.MessageType, body)
	if err != nil {
		return nil, err
	}
	return map[string]any{"json": string(decoded), "evidenceId": params.EvidenceID, "messageType": params.MessageType}, nil
}
