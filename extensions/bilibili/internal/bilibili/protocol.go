package bilibili

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Protocol interprets business descriptors in a caller-owned registry. The
// extension executable owns descriptor import and the platform's compiler.
type Protocol struct {
	files *protoregistry.Files
	types *dynamicpb.Types
}

func NewProtocol(files *protoregistry.Files) (*Protocol, error) {
	if files == nil {
		return nil, errors.New("BILIBILI_DESCRIPTOR_REQUIRED")
	}
	return &Protocol{files: files, types: dynamicpb.NewTypes(files)}, nil
}

// MethodName preserves the two path aliases from mitmproxy-addons/const.
// The /sub request is an HTTP upgrade URL, so its query is part of the alias
// rather than a gRPC call component.
func MethodName(path string) (protoreflect.FullName, error) {
	if path == "/bilibili.app.viewunite.mock.v1.View/View" {
		path = "/bilibili.app.viewunite.v1.View/View"
	}
	if path == "/sub?platform=web" {
		path = "/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel"
	}
	if strings.ContainsAny(path, "?#") {
		return "", errors.New("BILIBILI_GRPC_PATH_INVALID")
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) != 2 {
		return "", errors.New("BILIBILI_GRPC_PATH_INVALID")
	}
	name := protoreflect.FullName(parts[0] + "." + parts[1])
	if !name.IsValid() || parts[0] == "" || parts[1] == "" || strings.Contains(parts[1], ".") {
		return "", errors.New("BILIBILI_GRPC_PATH_INVALID")
	}
	return name, nil
}

func (p *Protocol) MethodMessage(path, direction string) (string, error) {
	name, err := MethodName(path)
	if err != nil {
		return "", err
	}
	descriptor, err := p.files.FindDescriptorByName(name)
	if err != nil {
		return "", fmt.Errorf("BILIBILI_METHOD_NOT_FOUND: %w", err)
	}
	method, ok := descriptor.(protoreflect.MethodDescriptor)
	if !ok {
		return "", errors.New("BILIBILI_DESCRIPTOR_NOT_METHOD")
	}
	switch direction {
	case "request":
		return string(method.Input().FullName()), nil
	case "response":
		return string(method.Output().FullName()), nil
	default:
		return "", errors.New("BILIBILI_DIRECTION_REQUIRED")
	}
}

func (p *Protocol) message(name string) (*dynamicpb.Message, error) {
	descriptor, err := p.files.FindDescriptorByName(protoreflect.FullName(name))
	if err != nil {
		return nil, err
	}
	message, ok := descriptor.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, errors.New("BILIBILI_DESCRIPTOR_NOT_MESSAGE")
	}
	return dynamicpb.NewMessage(message), nil
}

func (p *Protocol) Decode(name string, data []byte) (json.RawMessage, error) {
	message, err := p.message(name)
	if err != nil {
		return nil, err
	}
	if err = proto.Unmarshal(data, message); err != nil {
		return nil, err
	}
	return (protojson.MarshalOptions{UseProtoNames: true, Resolver: p.types}).Marshal(message)
}

func (p *Protocol) Encode(name string, data json.RawMessage) ([]byte, error) {
	message, err := p.message(name)
	if err != nil {
		return nil, err
	}
	if err = (protojson.UnmarshalOptions{Resolver: p.types}).Unmarshal(data, message); err != nil {
		return nil, err
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(message)
}

var headerMessages = map[string]string{
	"x-bili-locale-bin":       "bilibili.metadata.locale.Locale",
	"x-bili-metadata-bin":     "bilibili.metadata.Metadata",
	"x-bili-fawkes-req-bin":   "bilibili.metadata.fawkes.FawkesReq",
	"x-bili-fawkes-resp-bin":  "bilibili.metadata.fawkes.FawkesReply",
	"x-bili-restriction-bin":  "bilibili.metadata.restriction.Restriction",
	"x-bili-exps-bin":         "bilibili.metadata.parabox.Exps",
	"x-bili-device-bin":       "bilibili.metadata.device.Device",
	"x-bili-network-bin":      "bilibili.metadata.network.Network",
	"grpc-status-details-bin": "bilibili.rpc.Status",
}

// DecodeHeaders accepts initial headers and trailers. HTTP/1 folded trailers
// are already initial headers, so both transports use the same business decode.
// Binary values may be repeated or comma-joined and padded or unpadded base64.
// Invalid known metadata is an error; it never silently disappears.
func (p *Protocol) DecodeHeaders(headers, trailers map[string][]string) (map[string][]json.RawMessage, error) {
	result := map[string][]json.RawMessage{}
	for _, group := range []map[string][]string{headers, trailers} {
		for name, values := range group {
			name = strings.ToLower(name)
			message, known := headerMessages[name]
			if !known {
				continue
			}
			for _, value := range values {
				for _, part := range strings.Split(value, ",") {
					part = strings.TrimSpace(part)
					encoding := base64.RawStdEncoding.Strict()
					if strings.Contains(part, "=") {
						encoding = base64.StdEncoding.Strict()
					}
					data, err := encoding.DecodeString(part)
					if err != nil {
						return nil, fmt.Errorf("BILIBILI_HEADER_INVALID: %s: invalid base64", name)
					}
					decoded, err := p.Decode(message, data)
					if err != nil {
						return nil, fmt.Errorf("BILIBILI_HEADER_INVALID: %s: %w", name, err)
					}
					result[name] = append(result[name], decoded)
				}
			}
		}
	}
	return result, nil
}
