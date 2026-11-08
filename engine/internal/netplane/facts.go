package netplane

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
)

// Case metadata and selected JSON values share the generated public contract.
// Raw traffic remains available through the full flow/evidence readers.
type FlowFact = contracts.NetworkFlowFact
type FlowFacts = contracts.NetworkFlowFacts
type FieldValue = contracts.NetworkFieldValue
type FieldFacts = contracts.NetworkFieldFacts

func (n *Netplane) AttemptFlows(ctx context.Context, workspace, binding string, q contracts.AttemptNetFlowsParams) (FlowFacts, error) {
	return n.DB.ReadNetworkFlowFacts(ctx, workspace, binding, q)
}

func (n *Netplane) AttemptFields(ctx context.Context, workspace, binding string, q contracts.AttemptNetFieldsParams) (FieldFacts, error) {
	result := FieldFacts{FlowID: q.FlowID, BindingID: binding, Part: q.Part, ReadAt: store.Now(), Values: map[string]FieldValue{}}
	var flow contracts.Flow
	if _, err := n.DB.GetInWorkspace(ctx, "flow", q.FlowID, workspace, &flow); err != nil {
		return result, err
	}
	if flow.BindingID != binding {
		return result, errors.New("NETWORK_FACT_BINDING_MISMATCH")
	}
	metadataPart := q.Part == "requestHeaders" || q.Part == "responseHeaders" || q.Part == "query"
	var body []byte
	var refs []string
	var encoding, grpcEncoding string
	var framed bool
	if metadataPart {
		if flow.ExchangeRef == "" {
			return result, errors.New("NETWORK_FACT_EXCHANGE_UNAVAILABLE")
		}
		raw, _, release, err := n.Evidence.ReadOwned(ctx, flow.ExchangeRef, workspace)
		if err != nil {
			return result, err
		}
		defer release()
		refs = []string{flow.ExchangeRef}
		var exchange contracts.NetworkExchange
		if err = contracts.DecodeJSON(raw, &exchange); err != nil {
			return result, err
		}
		if exchange.FlowID != q.FlowID {
			return result, errors.New("NETWORK_FACT_EXCHANGE_MISMATCH")
		}
		if q.Part == "query" {
			u, err := url.Parse(flow.URL)
			if err != nil {
				return result, err
			}
			body, err = json.Marshal(u.Query())
			if err != nil {
				return result, err
			}
		} else {
			headers := exchange.Request.Headers
			if q.Part == "responseHeaders" {
				if exchange.Response.Status == 0 {
					return result, errors.New("NETWORK_FACT_HEADERS_UNAVAILABLE")
				}
				headers = exchange.Response.Headers
			}
			if q.Header != "" {
				values := []string{}
				for key, items := range headers {
					if strings.EqualFold(key, q.Header) {
						for _, item := range items {
							values = append(values, strings.Split(item, ",")...)
						}
					}
				}
				index := int64(0)
				if q.HeaderIndex != nil {
					index = *q.HeaderIndex
				} else if len(values) > 1 {
					return result, errors.New("NETWORK_FACT_HEADER_INDEX_REQUIRED")
				}
				if index >= int64(len(values)) {
					return result, errors.New("NETWORK_FACT_HEADER_UNAVAILABLE")
				}
				body, err = grpcBinaryValue(strings.TrimSpace(values[index]))
				if err != nil {
					return result, err
				}
			} else {
				body, err = json.Marshal(headers)
				if err != nil {
					return result, err
				}
			}
		}
	} else {
		if flow.Lifecycle != "closed" || flow.Incomplete || flow.Truncated {
			return result, errors.New("NETWORK_FACT_INCOMPLETE")
		}
		ref := flow.RequestBodyRef
		encoding = flow.RequestContentEncoding
		headers := flow.RequestHeaders
		if q.Part == "response" {
			ref, encoding, headers = flow.ResponseBodyRef, flow.ResponseContentEncoding, flow.ResponseHeaders
		}
		if q.Part == "deliveredResponse" {
			ref, headers = flow.DeliveredResponseBodyRef, flow.DeliveredResponseHeaders
			encoding = headerValue(headers, "Content-Encoding")
		}
		if ref == "" {
			return result, errors.New("NETWORK_FACT_BODY_UNAVAILABLE")
		}
		raw, _, release, err := n.Evidence.ReadOwned(ctx, ref, workspace)
		if err != nil {
			return result, err
		}
		defer release()
		body = raw
		refs = []string{ref}
		if flow.ExchangeRef != "" {
			refs = append(refs, flow.ExchangeRef)
		}
		framed = grpcMediaType(headerValue(headers, "Content-Type"))
		grpcEncoding = headerValue(headers, "Grpc-Encoding")
	}
	scope := &rewriteScope{pool: n.captureMemory, workspace: workspace}
	defer scope.close()
	body, err := scope.decode(ctx, body, encoding)
	if err != nil {
		return result, err
	}
	if framed {
		body, err = scope.decodeUnary(ctx, body, grpcEncoding)
		if err != nil {
			return result, err
		}
	}
	if q.MessageType != "" {
		charge, err := protoSchemaCharge(q.SchemaSources, q.SchemaRoots, q.SchemaDescriptorBase64)
		if err != nil {
			return result, err
		}
		if !n.ruleMemory.acquire(workspace, charge) {
			return result, errRuleMemory
		}
		defer n.ruleMemory.release(workspace, charge)
		schemas, err := LoadProto(ctx, q.SchemaSources, q.SchemaRoots, q.SchemaDescriptorBase64)
		if err != nil {
			return result, err
		}
		reservation, err := scope.scratch(len(body)*32 + 4096)
		if err != nil {
			return result, err
		}
		defer reservation()
		// Proto3 getter defaults (for example an empty pagination cursor) are
		// logical values. Optional/message presence remains absent when unset.
		body, err = schemas.toJSON(q.MessageType, body, true)
		if err != nil {
			return result, err
		}
	}
	bound, err := jsonScratchBound(body)
	if err != nil {
		return result, err
	}
	reservation, err := scope.scratch(bound)
	if err != nil {
		return result, err
	}
	defer reservation()
	decoded, err := strictJSON(body)
	if err != nil {
		return result, err
	}
	total := 0
	for _, path := range q.Paths {
		tokens, err := pointerTokens(path)
		if err != nil {
			return result, err
		}
		value, present, err := readJSONField(decoded, tokens)
		if err != nil {
			return result, err
		}
		if !present {
			result.Values[path] = FieldValue{}
			continue
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return result, err
		}
		total += len(encoded)
		if total > 4<<20 {
			return result, errors.New("NETWORK_FACT_FIELD_TOO_LARGE")
		}
		result.Values[path] = FieldValue{Present: true, Json: string(encoded)}
	}
	result.EvidenceRefs = refs
	return result, nil
}

func headerValue(headers map[string]string, name string) string {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}
