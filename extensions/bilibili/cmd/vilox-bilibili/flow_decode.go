package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"dev.vilox/engine/extensions/bilibili/internal/bilibili"
	"dev.vilox/engine/extensions/bilibili/internal/netplane"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
)

func flowDecode(ctx context.Context, data []byte, descriptor string) (bilibili.FlowDetails, error) {
	var input bilibili.FlowDecodeInput
	if err := parse(data, &input); err != nil {
		return bilibili.FlowDetails{}, err
	}
	flow := input.Flow
	result := bilibili.FlowDetails{SchemaVersion: 1, FlowID: flow.FlowID, Sections: []bilibili.FlowSection{}}
	if flow.FlowID == "" {
		return result, errors.New("BILIBILI_FLOW_ID_REQUIRED")
	}
	u, err := url.Parse(flow.URL)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return result, errors.New("BILIBILI_FLOW_URL_INVALID")
	}
	owned := map[string]bool{}
	for _, ref := range []string{flow.RequestBodyRef, flow.ResponseBodyRef, flow.RequestDecodedBodyRef, flow.ResponseDecodedBodyRef, flow.ForwardedRequestBodyRef, flow.DeliveredResponseBodyRef} {
		if ref != "" {
			owned[ref] = true
		}
	}
	for ref := range input.Payloads {
		if !owned[ref] {
			return result, fmt.Errorf("BILIBILI_PAYLOAD_NOT_FROM_FLOW: %s", ref)
		}
	}
	if input.Context != nil {
		if descriptor != "" || input.DescriptorBase64 != nil {
			return result, errors.New("BILIBILI_DESCRIPTOR_SOURCE_CONFLICT")
		}
		input.DescriptorBase64, err = bilibili.DescriptorContext(*input.Context)
		if err != nil {
			return result, err
		}
		section := bilibili.FlowSection{ID: "descriptor.context", Kind: "metadata", Title: "Declared immutable descriptor context"}
		finishSection(&section, map[string]any{"descriptorSource": input.Context.Source, "complete": input.Context.Complete}, nil)
		result.Sections = append(result.Sections, section)
	}
	schemas, err := registryWithBytes(ctx, descriptor, input.DescriptorBase64)
	if err != nil {
		return result, err
	}
	protocol, err := bilibili.NewProtocol(schemas.Files)
	if err != nil {
		return result, err
	}
	complete := flow.Lifecycle == "closed" && !flow.Incomplete && !flow.Truncated
	for _, direction := range []string{"request", "response"} {
		headers, trailers := flow.RequestHeaders, flow.RequestTrailers
		if direction == "response" {
			headers, trailers = flow.ResponseHeaders, flow.ResponseTrailers
		}
		decoded, decodeErr := protocol.DecodeHeaders(headerValues(headers), headerValues(trailers))
		status, message, businessCode := headerValue(trailers, "grpc-status"), headerValue(trailers, "grpc-message"), headerValue(headers, "bili-status-code")
		if status == "" {
			status, message = headerValue(headers, "grpc-status"), headerValue(headers, "grpc-message")
		}
		if direction == "response" && status == "" {
			status, message = flow.GrpcStatus, flow.GrpcStatusMessage
		}
		if decodeErr != nil || len(decoded) != 0 || status != "" || businessCode != "" {
			section := bilibili.FlowSection{ID: direction + ".metadata", Kind: "metadata", Title: direction + " metadata"}
			detail := map[string]any{"direction": direction, "headers": decoded}
			if status != "" {
				detail["grpcStatus"], detail["grpcMessage"] = status, message
			}
			if businessCode != "" {
				detail["biliStatusCode"] = businessCode
			}
			finishSection(&section, detail, decodeErr)
			result.Sections = append(result.Sections, section)
		}
	}
	requestType, responseType := input.RequestMessageType, input.ResponseMessageType
	grpc := flow.Grpc || strings.HasPrefix(strings.ToLower(flow.RequestContentType), "application/grpc") || strings.HasPrefix(strings.ToLower(flow.ResponseContentType), "application/grpc")
	neuron := u.Hostname() == "dataflow.biliapi.com" || hasHeader(flow.RequestHeaders, "neuron-events") && strings.HasPrefix(strings.ToLower(flow.RequestContentType), "application/octet-stream")
	adKind := bilibili.AdvertisingKind(strings.ToLower(u.Hostname()), u.Path)
	for _, direction := range []string{"request", "response"} {
		kind, messageType := "", requestType
		if direction == "response" {
			messageType = responseType
		}
		switch {
		case direction == "request" && neuron:
			kind = "neuron"
		case direction == "request" && adKind != "":
			kind = "advertising"
		case grpc || messageType != "":
			kind = "grpc"
		}
		if kind == "" {
			continue
		}
		if kind == "grpc" && direction == "response" && flow.ResponseBodyRef == "" && flow.ResponseDecodedBodyRef == "" && flow.GrpcStatus != "" && flow.GrpcStatus != "0" {
			continue // A trailers-only error has terminal metadata and no message body.
		}
		section := bilibili.FlowSection{ID: direction + "." + kind, Kind: kind, Title: direction + " " + kind}
		if adKind == "monitor" && direction == "request" {
			report, err := bilibili.DecodeAdvertising(adKind, u.Path, nil, u.Query())
			finishSection(&section, report, err)
			result.Sections = append(result.Sections, section)
			continue
		}
		if !complete && !(direction == "request" && flow.RequestComplete) {
			section.Status = "partial"
			section.Error = &bilibili.DetailError{Code: "INCOMPLETE_FLOW", Message: "Body decoding requires a complete direction: a committed request upload or a closed, complete response; original traffic remains available."}
			result.Sections = append(result.Sections, section)
			continue
		}
		body, ref, bodyErr := flowBody(flow, direction, input.Payloads)
		if ref != "" {
			section.EvidenceIDs = []string{ref}
		}
		if bodyErr != nil {
			section.Status = "error"
			code := bodyErr.Error()
			switch code {
			case "PAYLOAD_REQUIRED":
				section.Status = "unsupported"
			case "PAYLOAD_IDENTITY_MISMATCH":
			default:
				code = "HTTP_CONTENT_DECODE_FAILED"
			}
			section.Error = &bilibili.DetailError{Code: code, Message: bodyErr.Error()}
			result.Sections = append(result.Sections, section)
			continue
		}
		switch kind {
		case "neuron":
			decoder, err := bilibili.NewNeuronDecoder(schemas.Files)
			if err != nil {
				finishSection(&section, nil, err)
				break
			}
			batch := decoder.DecodeRecordIO(body)
			detail := map[string]any{"batch": batch}
			if input.NeuronQuery != nil {
				query, err := decoder.QueryRecordIO(body, *input.NeuronQuery)
				if err != nil {
					finishSection(&section, nil, err)
					break
				}
				detail["query"] = query
			}
			finishSection(&section, detail, nil)
			if len(batch.Issues) != 0 || len(batch.Errors) != 0 {
				section.Status = "partial"
				section.Error = &bilibili.DetailError{Code: "NEURON_BATCH_PARTIAL", Message: "Rejected RecordIO regions or protobuf records are retained in the batch diagnostics."}
			}
		case "advertising":
			report, err := bilibili.DecodeAdvertising(adKind, u.Path, body, u.Query())
			finishSection(&section, report, err)
		case "grpc":
			var err error
			if messageType == "" {
				messageType, err = protocol.MethodMessage(u.RequestURI(), direction)
			}
			if err != nil {
				section.Status = "unsupported"
				section.Error = &bilibili.DetailError{Code: "DESCRIPTOR_REQUIRED", Message: "Import a descriptor containing this method, or explicitly supply its message type."}
				break
			}
			headers := flow.RequestHeaders
			if direction == "response" {
				headers = flow.ResponseHeaders
			}
			messages := []netplane.GRPCMessage{{Body: body}}
			if grpc {
				messages, err = netplane.DecodeGRPC(body, headerValue(headers, "grpc-encoding"))
			}
			if err != nil {
				finishSection(&section, nil, err)
				break
			}
			if messageType == "bilibili.broadcast.v1.BroadcastFrame" {
				section.Kind, section.ID, section.Title = "moss", direction+".moss", direction+" Moss"
				frames := []map[string]any{}
				failures := []map[string]any{}
				opaque := []map[string]any{}
				for index, message := range messages {
					frame, decodeErr := protocol.DecodeMoss(message.Body)
					if decodeErr != nil {
						failures = append(failures, map[string]any{"index": index, "message": decodeErr.Error()})
						continue
					}
					frames = append(frames, map[string]any{"index": index, "compressed": message.Compressed, "frame": frame})
					if frame.TypeURL != "" && frame.Decoded == nil {
						opaque = append(opaque, map[string]any{"index": index, "typeUrl": frame.TypeURL})
					}
				}
				finishSection(&section, map[string]any{"direction": direction, "framed": grpc, "frames": frames, "errors": failures, "unsupported": opaque}, nil)
				messageFailures(&section, len(frames), failures)
				if len(opaque) != 0 && section.Status == "decoded" {
					section.Status = "partial"
					section.Error = &bilibili.DetailError{Code: "DESCRIPTOR_REQUIRED", Message: "Moss envelopes are decoded; unknown Any bodies retain their original bytes and require their descriptors."}
				}
			} else {
				decoded := []map[string]any{}
				failures := []map[string]any{}
				for index, message := range messages {
					value, decodeErr := protocol.Decode(messageType, message.Body)
					if decodeErr != nil {
						failures = append(failures, map[string]any{"index": index, "message": decodeErr.Error()})
						continue
					}
					decoded = append(decoded, map[string]any{"index": index, "compressed": message.Compressed, "message": value})
				}
				finishSection(&section, map[string]any{"direction": direction, "framed": grpc, "messageType": messageType, "messages": decoded, "errors": failures}, nil)
				messageFailures(&section, len(decoded), failures)
			}
		}
		result.Sections = append(result.Sections, section)
	}
	result.Status = "unsupported"
	decoded, failed := false, false
	for _, section := range result.Sections {
		decoded = decoded || section.Status == "decoded" || section.Status == "partial"
		failed = failed || section.Status != "decoded"
	}
	if decoded {
		result.Status = "decoded"
		if failed || !complete {
			result.Status = "partial"
		}
	} else {
		for _, section := range result.Sections {
			if section.Status == "error" {
				result.Status = "error"
			}
		}
	}
	return result, nil
}

func flowBody(flow contracts.Flow, direction string, payloads map[string][]byte) ([]byte, string, error) {
	ref, decodedRef, encoding, hash, size := flow.RequestBodyRef, flow.RequestDecodedBodyRef, flow.RequestContentEncoding, flow.RequestHash, flow.RequestSize
	if direction == "response" {
		ref, decodedRef, encoding, hash, size = flow.ResponseBodyRef, flow.ResponseDecodedBodyRef, flow.ResponseContentEncoding, flow.ResponseHash, flow.ResponseSize
	}
	body, exists := payloads[ref]
	if ref == "" || !exists {
		return nil, ref, errors.New("PAYLOAD_REQUIRED")
	}
	if hash != "" && digest.Hash(body) != hash || size != "" && fmt.Sprint(len(body)) != size {
		return nil, ref, errors.New("PAYLOAD_IDENTITY_MISMATCH")
	}
	if decodedRef != "" {
		body, exists := payloads[decodedRef]
		if !exists {
			return nil, decodedRef, errors.New("PAYLOAD_REQUIRED")
		}
		return body, decodedRef, nil
	}
	// The request publisher seals original wire bytes before an upstream
	// response finishes. Decode those exact bytes when no derived body exists.
	decoded, err := netplane.DecodeHTTPContent(body, encoding)
	return decoded, ref, err
}

func finishSection(section *bilibili.FlowSection, value any, err error) {
	if err == nil {
		section.Data, err = json.Marshal(value)
	}
	if err == nil {
		section.Status = "decoded"
		return
	}
	code := "INVALID_PAYLOAD"
	if errors.Is(err, netplane.ErrGRPCCompression) {
		code = "UNSUPPORTED_ENCODING"
		section.Status = "unsupported"
	} else {
		section.Status = "error"
	}
	section.Error = &bilibili.DetailError{Code: code, Message: err.Error()}
}

func messageFailures(section *bilibili.FlowSection, decoded int, failures []map[string]any) {
	if len(failures) == 0 {
		return
	}
	section.Status = "error"
	if decoded > 0 {
		section.Status = "partial"
	}
	section.Error = &bilibili.DetailError{Code: "INVALID_PAYLOAD", Message: "Individual protobuf messages failed; indexed errors and valid messages are retained."}
}

func headerValues(headers map[string]string) map[string][]string {
	values := map[string][]string{}
	for name, value := range headers {
		values[name] = []string{value}
	}
	return values
}

func headerValue(headers map[string]string, name string) string {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

func hasHeader(headers map[string]string, name string) bool {
	for key := range headers {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}
