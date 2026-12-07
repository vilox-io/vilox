package bilibili

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"

	"dev.vilox/engine/extensions/bilibili/internal/netplane"
	"dev.vilox/engine/internal/digest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

func ParseCLIInput(data []byte, target any) error {
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("BILIBILI_INPUT_REQUIRES_ONE_OBJECT")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("BILIBILI_INPUT_INVALID: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("BILIBILI_INPUT_REQUIRES_ONE_OBJECT")
	}
	return nil
}

func detachDescriptorBase64(data []byte) ([]byte, []byte, error) {
	var document map[string]json.RawMessage
	if json.Unmarshal(data, &document) != nil || document == nil {
		return data, nil, nil
	}
	raw, found := document["descriptorBase64"]
	if !found {
		return data, nil, nil
	}
	var descriptor []byte
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return nil, nil, fmt.Errorf("BILIBILI_INPUT_INVALID: %w", err)
	}
	delete(document, "descriptorBase64")
	stripped, err := json.Marshal(document)
	if err != nil {
		return nil, nil, err
	}
	return stripped, descriptor, nil
}

func RegistryCLI(ctx context.Context, descriptor string) (*netplane.Schemas, error) {
	return RegistryBytesCLI(ctx, descriptor, nil)
}

func RegistryBytesCLI(ctx context.Context, descriptor string, data []byte) (*netplane.Schemas, error) {
	if descriptor != "" && data != nil {
		return nil, errors.New("BILIBILI_DESCRIPTOR_SOURCE_CONFLICT")
	}
	sources, roots, err := ProtocolSchemas()
	if err != nil {
		return nil, err
	}
	builtin, err := netplane.CompileProto(ctx, sources, roots)
	if err != nil || descriptor == "" && data == nil {
		return builtin, err
	}
	if descriptor != "" {
		file, openErr := os.Open(descriptor)
		if openErr != nil {
			return nil, openErr
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, 16<<20+1))
	}
	if err != nil || len(data) > 16<<20 {
		return nil, errors.New("BILIBILI_DESCRIPTOR_UNREADABLE_OR_TOO_LARGE")
	}
	imported, err := netplane.DescriptorSet(data)
	if err != nil {
		return nil, err
	}
	files := new(protoregistry.Files)
	imported.Files.RangeFiles(func(file protoreflect.FileDescriptor) bool {
		err = files.RegisterFile(file)
		return err == nil
	})
	if err != nil {
		return nil, err
	}
	builtin.Files.RangeFiles(func(file protoreflect.FileDescriptor) bool {
		if _, exists := files.FindFileByPath(file.Path()); exists == nil {
			return true
		}
		err = files.RegisterFile(file)
		return err == nil
	})
	return &netplane.Schemas{Files: files}, err
}

func ExecuteAdCLI(command string, data []byte) (any, error) {
	switch command {
	case "ad correlate":
		var input CorrelationInput
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return InjectCorrelation(input)
	case "ad query":
		var input struct {
			Report AdvertisingReport `json:"report"`
			Query  AdvertisingQuery  `json:"query"`
		}
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return QueryAdvertising(input.Report, input.Query)
	case "wise audit":
		var input WiseAuditInput
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return AuditWise(input)
	default:
		return nil, errors.New("BILIBILI_AD_COMMAND_UNKNOWN")
	}
}

func ExecuteBuildSourceCLI(ctx context.Context, command string, data []byte) (any, error) {
	switch command {
	case "resolve-app":
		var input ResolveAppInput
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return ResolveApp(ctx, input)
	case "search":
		var input SearchInput
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return SearchSources(ctx, input)
	case "read":
		var input struct {
			Ref    string `json:"ref"`
			Commit string `json:"commit"`
		}
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return ReadSource(ctx, input.Ref, input.Commit)
	case "publish":
		var input PublishInput
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return PublishKnowledge(ctx, input)
	case "tapd read":
		var input TapdInput
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return TapdRead(ctx, input)
	case "fawkes download":
		var input FawkesDownloadInput
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return FawkesDownload(ctx, input)
	case "neuron query":
		var input struct {
			Body  []byte      `json:"bodyBase64"`
			Query NeuronQuery `json:"query"`
		}
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		schemas, err := RegistryCLI(ctx, "")
		if err != nil {
			return nil, err
		}
		decoder, err := NewNeuronDecoder(schemas.Files)
		if err != nil {
			return nil, err
		}
		return decoder.QueryRecordIO(input.Body, input.Query)
	default:
		return nil, errors.New("BILIBILI_BUILDSOURCE_COMMAND_UNKNOWN")
	}
}

func ExecuteProtocolCLI(ctx context.Context, command string, data []byte, descriptor string) (any, error) {
	if command == "bsr fetch" {
		var input struct {
			RemoteConfig
			Owners    []string `json:"owners"`
			Reference string   `json:"reference"`
		}
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		return (RemoteClient{Config: input.RemoteConfig}).BSRFetch(ctx, input.Owners, input.Reference)
	}
	if command == "bsr references" {
		var input struct {
			RemoteConfig
			Module string `json:"module"`
		}
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		result, err := (RemoteClient{Config: input.RemoteConfig}).BSRReferences(ctx, input.Module)
		return map[string]any{"references": result}, err
	}
	if command == "flow decode" {
		return FlowDecodeCLI(ctx, data, descriptor)
	}
	if command == "schema compile" {
		var input struct {
			Sources map[string]string `json:"sources"`
			Roots   []string          `json:"roots"`
		}
		if err := ParseCLIInput(data, &input); err != nil {
			return nil, err
		}
		schemas, err := netplane.CompileProto(ctx, input.Sources, input.Roots)
		if err != nil {
			return nil, err
		}
		set := &descriptorpb.FileDescriptorSet{}
		schemas.Files.RangeFiles(func(file protoreflect.FileDescriptor) bool {
			set.File = append(set.File, protodesc.ToFileDescriptorProto(file))
			return true
		})
		sort.Slice(set.File, func(i, j int) bool { return set.File[i].GetName() < set.File[j].GetName() })
		encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(set)
		return map[string]any{"descriptorBase64": encoded}, err
	}
	wire, resourceDescriptor, err := detachDescriptorBase64(data)
	if err != nil {
		return nil, err
	}
	schemas, err := RegistryBytesCLI(ctx, descriptor, resourceDescriptor)
	if err != nil {
		return nil, err
	}
	protocol, err := NewProtocol(schemas.Files)
	if err != nil {
		return nil, err
	}
	switch command {
	case "export curl", "export grpcurl":
		var input ExportInput
		if err := ParseCLIInput(wire, &input); err != nil {
			return nil, err
		}
		input.Descriptor = resourceDescriptor
		return protocol.ExportCommand(strings.TrimPrefix(command, "export "), input)
	case "image preview":
		var input struct {
			Body []byte `json:"bodyBase64"`
		}
		if err := ParseCLIInput(wire, &input); err != nil {
			return nil, err
		}
		return AVIFPreview(input.Body)
	case "method resolve":
		var input struct {
			Path      string `json:"path"`
			Direction string `json:"direction"`
		}
		if err := ParseCLIInput(wire, &input); err != nil {
			return nil, err
		}
		message, err := protocol.MethodMessage(input.Path, input.Direction)
		return map[string]any{"messageType": message}, err
	case "grpc decode", "grpc encode":
		return grpcCLICommand(protocol, command, wire)
	case "headers decode":
		var input struct {
			Headers  map[string][]string `json:"headers"`
			Trailers map[string][]string `json:"trailers"`
		}
		if err := ParseCLIInput(wire, &input); err != nil {
			return nil, err
		}
		return protocol.DecodeHeaders(input.Headers, input.Trailers)
	case "neuron decode":
		var input struct {
			Body []byte `json:"bodyBase64"`
		}
		if err := ParseCLIInput(wire, &input); err != nil {
			return nil, err
		}
		decoder, err := NewNeuronDecoder(schemas.Files)
		if err != nil {
			return nil, err
		}
		return decoder.DecodeRecordIO(input.Body), nil
	case "moss decode", "moss rewrite":
		var input struct {
			Body        []byte          `json:"bodyBase64"`
			Replacement json.RawMessage `json:"replacement"`
		}
		if err := ParseCLIInput(wire, &input); err != nil {
			return nil, err
		}
		if command == "moss decode" {
			return protocol.DecodeMoss(input.Body)
		}
		body, err := protocol.RewriteMoss(input.Body, input.Replacement)
		return map[string]any{"bodyBase64": body}, err
	default:
		return nil, errors.New("BILIBILI_PROTOCOL_COMMAND_UNKNOWN")
	}
}

type grpcCLIMessage struct {
	Compressed bool            `json:"compressed"`
	Message    json.RawMessage `json:"message"`
}

func grpcCLICommand(protocol *Protocol, command string, data []byte) (any, error) {
	var input struct {
		Body        []byte           `json:"bodyBase64"`
		MessageType string           `json:"messageType"`
		Path        string           `json:"path"`
		Direction   string           `json:"direction"`
		Framed      *bool            `json:"framed"`
		Encoding    string           `json:"encoding"`
		Message     json.RawMessage  `json:"message"`
		Messages    []grpcCLIMessage `json:"messages"`
	}
	if err := ParseCLIInput(data, &input); err != nil {
		return nil, err
	}
	messageType := input.MessageType
	if input.Path != "" {
		var err error
		messageType, err = protocol.MethodMessage(input.Path, input.Direction)
		if err != nil {
			return nil, err
		}
		if input.MessageType != "" && messageType != input.MessageType {
			return nil, errors.New("BILIBILI_MESSAGE_TYPE_CONFLICT")
		}
	}
	if messageType == "" {
		return nil, errors.New("BILIBILI_MESSAGE_TYPE_REQUIRED")
	}
	if input.Framed == nil {
		return nil, errors.New("BILIBILI_FRAMED_MODE_REQUIRED")
	}
	framed := *input.Framed
	if framed {
		if err := ValidateGRPCEncodingCLI(input.Encoding); err != nil {
			return nil, err
		}
	}
	if command == "grpc decode" {
		frames := []netplane.GRPCMessage{{Body: input.Body}}
		if framed {
			var err error
			frames, err = netplane.DecodeGRPC(input.Body, input.Encoding)
			if err != nil {
				return nil, err
			}
		} else if input.Encoding != "" && input.Encoding != "identity" {
			return nil, errors.New("PROTO_ENCODING_REQUIRES_FRAME")
		}
		messages := []grpcCLIMessage{}
		for _, frame := range frames {
			decoded, err := protocol.Decode(messageType, frame.Body)
			if err != nil {
				return nil, err
			}
			messages = append(messages, grpcCLIMessage{Compressed: frame.Compressed, Message: decoded})
		}
		return map[string]any{"messageType": messageType, "messages": messages, "framed": framed}, nil
	}
	if input.Messages != nil && input.Message != nil {
		return nil, errors.New("BILIBILI_MESSAGE_INPUT_CONFLICT")
	}
	messages := input.Messages
	if input.Message != nil {
		messages = []grpcCLIMessage{{Compressed: input.Encoding != "" && input.Encoding != "identity", Message: input.Message}}
	}
	if len(messages) == 0 || !framed && len(messages) != 1 {
		return nil, errors.New("BILIBILI_MESSAGE_COUNT_INVALID")
	}
	frames := []netplane.GRPCMessage{}
	for _, message := range messages {
		body, err := protocol.Encode(messageType, message.Message)
		if err != nil {
			return nil, err
		}
		if !framed && message.Compressed {
			return nil, errors.New("PROTO_ENCODING_REQUIRES_FRAME")
		}
		frames = append(frames, netplane.GRPCMessage{Compressed: message.Compressed, Body: body})
	}
	body := frames[0].Body
	var err error
	if framed {
		body, err = netplane.EncodeGRPC(frames, input.Encoding)
	} else if input.Encoding != "" && input.Encoding != "identity" {
		return nil, errors.New("PROTO_ENCODING_REQUIRES_FRAME")
	}
	return map[string]any{"bodyBase64": body, "messageType": messageType, "framed": framed}, err
}

func ValidateGRPCEncodingCLI(encoding string) error {
	switch encoding {
	case "", "identity", "gzip", "deflate", "zstd":
		return nil
	default:
		return fmt.Errorf("%w: %s", netplane.ErrGRPCCompression, encoding)
	}
}

func FlowDecodeCLI(ctx context.Context, data []byte, descriptor string) (FlowDetails, error) {
	var input FlowDecodeInput
	if err := ParseCLIInput(data, &input); err != nil {
		return FlowDetails{}, err
	}
	flow := input.Flow
	result := FlowDetails{SchemaVersion: 1, FlowID: flow.FlowID, Sections: []FlowSection{}}
	if flow.FlowID == "" {
		return result, errors.New("BILIBILI_FLOW_ID_REQUIRED")
	}
	target, err := url.Parse(flow.URL)
	if err != nil || target.Hostname() == "" || target.Scheme != "http" && target.Scheme != "https" {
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
		input.DescriptorBase64, err = DescriptorContext(*input.Context)
		if err != nil {
			return result, err
		}
		section := FlowSection{ID: "descriptor.context", Kind: "metadata", Title: "Declared immutable descriptor context"}
		FinishFlowSection(&section, map[string]any{"descriptorSource": input.Context.Source, "complete": input.Context.Complete}, nil)
		result.Sections = append(result.Sections, section)
	}
	schemas, err := RegistryBytesCLI(ctx, descriptor, input.DescriptorBase64)
	if err != nil {
		return result, err
	}
	protocol, err := NewProtocol(schemas.Files)
	if err != nil {
		return result, err
	}
	complete := flow.Lifecycle == "closed" && !flow.Incomplete && !flow.Truncated
	for _, direction := range []string{"request", "response"} {
		headers, trailers := flow.RequestHeaders, flow.RequestTrailers
		if direction == "response" {
			headers, trailers = flow.ResponseHeaders, flow.ResponseTrailers
		}
		decoded, decodeErr := protocol.DecodeHeaders(flowHeaderValues(headers), flowHeaderValues(trailers))
		status, message, businessCode := flowHeaderValue(trailers, "grpc-status"), flowHeaderValue(trailers, "grpc-message"), flowHeaderValue(headers, "bili-status-code")
		if status == "" {
			status, message = flowHeaderValue(headers, "grpc-status"), flowHeaderValue(headers, "grpc-message")
		}
		if direction == "response" && status == "" {
			status, message = flow.GrpcStatus, flow.GrpcStatusMessage
		}
		if decodeErr != nil || len(decoded) != 0 || status != "" || businessCode != "" {
			section := FlowSection{ID: direction + ".metadata", Kind: "metadata", Title: direction + " metadata"}
			detail := map[string]any{"direction": direction, "headers": decoded}
			if status != "" {
				detail["grpcStatus"], detail["grpcMessage"] = status, message
			}
			if businessCode != "" {
				detail["biliStatusCode"] = businessCode
			}
			FinishFlowSection(&section, detail, decodeErr)
			result.Sections = append(result.Sections, section)
		}
	}
	requestType, responseType := input.RequestMessageType, input.ResponseMessageType
	grpc := flow.Grpc || strings.HasPrefix(strings.ToLower(flow.RequestContentType), "application/grpc") || strings.HasPrefix(strings.ToLower(flow.ResponseContentType), "application/grpc")
	neuron := target.Hostname() == "dataflow.biliapi.com" || flowHasHeader(flow.RequestHeaders, "neuron-events") && strings.HasPrefix(strings.ToLower(flow.RequestContentType), "application/octet-stream")
	adKind := AdvertisingKind(strings.ToLower(target.Hostname()), target.Path)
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
			continue
		}
		section := FlowSection{ID: direction + "." + kind, Kind: kind, Title: direction + " " + kind}
		if adKind == "monitor" && direction == "request" {
			report, decodeErr := DecodeAdvertising(adKind, target.Path, nil, target.Query())
			FinishFlowSection(&section, report, decodeErr)
			result.Sections = append(result.Sections, section)
			continue
		}
		if !complete && !(direction == "request" && flow.RequestComplete) {
			section.Status = "partial"
			section.Error = &DetailError{Code: "INCOMPLETE_FLOW", Message: "Body decoding requires a complete direction: a committed request upload or a closed, complete response; original traffic remains available."}
			result.Sections = append(result.Sections, section)
			continue
		}
		body, ref, bodyErr := flowBodyCLI(flow, direction, input.Payloads)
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
			section.Error = &DetailError{Code: code, Message: bodyErr.Error()}
			result.Sections = append(result.Sections, section)
			continue
		}
		switch kind {
		case "neuron":
			decoder, decoderErr := NewNeuronDecoder(schemas.Files)
			if decoderErr != nil {
				FinishFlowSection(&section, nil, decoderErr)
				break
			}
			batch := decoder.DecodeRecordIO(body)
			detail := map[string]any{"batch": batch}
			if input.NeuronQuery != nil {
				query, queryErr := decoder.QueryRecordIO(body, *input.NeuronQuery)
				if queryErr != nil {
					FinishFlowSection(&section, nil, queryErr)
					break
				}
				detail["query"] = query
			}
			FinishFlowSection(&section, detail, nil)
			if len(batch.Issues) != 0 || len(batch.Errors) != 0 {
				section.Status = "partial"
				section.Error = &DetailError{Code: "NEURON_BATCH_PARTIAL", Message: "Rejected RecordIO regions or protobuf records are retained in the batch diagnostics."}
			}
		case "advertising":
			report, decodeErr := DecodeAdvertising(adKind, target.Path, body, target.Query())
			FinishFlowSection(&section, report, decodeErr)
		case "grpc":
			var decodeErr error
			if messageType == "" {
				messageType, decodeErr = protocol.MethodMessage(target.RequestURI(), direction)
			}
			if decodeErr != nil {
				section.Status = "unsupported"
				section.Error = &DetailError{Code: "DESCRIPTOR_REQUIRED", Message: "Import a descriptor containing this method, or explicitly supply its message type."}
				break
			}
			headers := flow.RequestHeaders
			if direction == "response" {
				headers = flow.ResponseHeaders
			}
			messages := []netplane.GRPCMessage{{Body: body}}
			if grpc {
				messages, decodeErr = netplane.DecodeGRPC(body, flowHeaderValue(headers, "grpc-encoding"))
			}
			if decodeErr != nil {
				FinishFlowSection(&section, nil, decodeErr)
				break
			}
			if messageType == "bilibili.broadcast.v1.BroadcastFrame" {
				section.Kind, section.ID, section.Title = "moss", direction+".moss", direction+" Moss"
				frames := []map[string]any{}
				failures := []map[string]any{}
				opaque := []map[string]any{}
				for index, message := range messages {
					frame, frameErr := protocol.DecodeMoss(message.Body)
					if frameErr != nil {
						failures = append(failures, map[string]any{"index": index, "message": frameErr.Error()})
						continue
					}
					frames = append(frames, map[string]any{"index": index, "compressed": message.Compressed, "frame": frame})
					if frame.TypeURL != "" && frame.Decoded == nil {
						opaque = append(opaque, map[string]any{"index": index, "typeUrl": frame.TypeURL})
					}
				}
				FinishFlowSection(&section, map[string]any{"direction": direction, "framed": grpc, "frames": frames, "errors": failures, "unsupported": opaque}, nil)
				flowMessageFailures(&section, len(frames), failures)
				if len(opaque) != 0 && section.Status == "decoded" {
					section.Status = "partial"
					section.Error = &DetailError{Code: "DESCRIPTOR_REQUIRED", Message: "Moss envelopes are decoded; unknown Any bodies retain their original bytes and require their descriptors."}
				}
			} else {
				decoded := []map[string]any{}
				failures := []map[string]any{}
				for index, message := range messages {
					value, messageErr := protocol.Decode(messageType, message.Body)
					if messageErr != nil {
						failures = append(failures, map[string]any{"index": index, "message": messageErr.Error()})
						continue
					}
					decoded = append(decoded, map[string]any{"index": index, "compressed": message.Compressed, "message": value})
				}
				FinishFlowSection(&section, map[string]any{"direction": direction, "framed": grpc, "messageType": messageType, "messages": decoded, "errors": failures}, nil)
				flowMessageFailures(&section, len(decoded), failures)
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

func flowBodyCLI(flow Flow, direction string, payloads map[string][]byte) ([]byte, string, error) {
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
	decoded, err := netplane.DecodeHTTPContent(body, encoding)
	return decoded, ref, err
}

func FinishFlowSection(section *FlowSection, value any, err error) {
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
	section.Error = &DetailError{Code: code, Message: err.Error()}
}

func flowMessageFailures(section *FlowSection, decoded int, failures []map[string]any) {
	if len(failures) == 0 {
		return
	}
	section.Status = "error"
	if decoded > 0 {
		section.Status = "partial"
	}
	section.Error = &DetailError{Code: "INVALID_PAYLOAD", Message: "Individual protobuf messages failed; indexed errors and valid messages are retained."}
}

func flowHeaderValues(headers map[string]string) map[string][]string {
	values := map[string][]string{}
	for name, value := range headers {
		values[name] = []string{value}
	}
	return values
}

func FlowHeaderValue(headers map[string]string, name string) string {
	return flowHeaderValue(headers, name)
}

func flowHeaderValue(headers map[string]string, name string) string {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

func flowHasHeader(headers map[string]string, name string) bool {
	for key := range headers {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}
