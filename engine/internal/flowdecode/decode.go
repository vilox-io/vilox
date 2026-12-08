// Package flowdecode decodes captured bodies against the protocol descriptor
// selected by the active platform plugin.
package flowdecode

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/vilox-io/vilox/engine/protodescriptor"
	"github.com/klauspost/compress/zstd"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

const maxDecodedBody = 1 << 20

func DecodeGRPC(descriptorBase64, method string, raw []byte, encoding string) ([]json.RawMessage, error) {
	return decodeGRPC(descriptorBase64, method, raw, encoding, false)
}

// DecodeGRPCRequest decodes the client's framed messages against the method's
// input type.
func DecodeGRPCRequest(descriptorBase64, method string, raw []byte, encoding string) ([]json.RawMessage, error) {
	return decodeGRPC(descriptorBase64, method, raw, encoding, true)
}

func decodeGRPC(descriptorBase64, method string, raw []byte, encoding string, request bool) ([]json.RawMessage, error) {
	files, message, err := methodMessage(descriptorBase64, method, request)
	if err != nil {
		return nil, err
	}
	messages := []json.RawMessage{}
	for len(raw) > 0 {
		if len(raw) < 5 {
			return nil, errors.New("GRPC_FRAME_TRUNCATED")
		}
		compressed := raw[0] == 1
		if raw[0] > 1 {
			return nil, errors.New("GRPC_COMPRESSION_FLAG_INVALID")
		}
		length := int(binary.BigEndian.Uint32(raw[1:5]))
		if length < 0 || length > len(raw)-5 {
			return nil, errors.New("GRPC_FRAME_TRUNCATED")
		}
		payload := raw[5 : 5+length]
		raw = raw[5+length:]
		if payload, err = decompress(payload, compressed, encoding); err != nil {
			return nil, err
		}
		data, err := messageJSON(files, message, payload)
		if err != nil {
			return nil, err
		}
		messages = append(messages, data)
	}
	return messages, nil
}

func methodMessage(descriptorBase64, method string, request bool) (*protoregistry.Files, protoreflect.FullName, error) {
	files, err := descriptorFiles(descriptorBase64)
	if err != nil {
		return nil, "", err
	}
	trimmed := strings.TrimPrefix(method, "/")
	service, name, found := strings.Cut(trimmed, "/")
	if !found || service == "" || name == "" {
		return nil, "", errors.New("GRPC_METHOD_PATH_INVALID")
	}
	descriptor, err := files.FindDescriptorByName(protoreflect.FullName(service))
	if err != nil {
		return nil, "", err
	}
	serviceDescriptor, ok := descriptor.(protoreflect.ServiceDescriptor)
	if !ok {
		return nil, "", errors.New("GRPC_SERVICE_DESCRIPTOR_REQUIRED")
	}
	methodDescriptor := serviceDescriptor.Methods().ByName(protoreflect.Name(name))
	if methodDescriptor == nil {
		return nil, "", fmt.Errorf("GRPC_METHOD_NOT_FOUND: %s", method)
	}
	if request {
		return files, methodDescriptor.Input().FullName(), nil
	}
	return files, methodDescriptor.Output().FullName(), nil
}

func descriptorFiles(encoded string) (*protoregistry.Files, error) {
	if encoded == "" {
		return nil, errors.New("PROTOCOL_DESCRIPTOR_UNAVAILABLE")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	return protodescriptor.Parse(raw)
}

func messageJSON(files *protoregistry.Files, name protoreflect.FullName, raw []byte) (json.RawMessage, error) {
	descriptor, err := files.FindDescriptorByName(name)
	if err != nil {
		return nil, err
	}
	message, ok := descriptor.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, errors.New("PROTOCOL_MESSAGE_DESCRIPTOR_REQUIRED")
	}
	value := dynamicpb.NewMessage(message)
	if err = proto.Unmarshal(raw, value); err != nil {
		return nil, err
	}
	return protojson.MarshalOptions{UseProtoNames: true, Resolver: dynamicpb.NewTypes(files)}.Marshal(value)
}

func decompress(payload []byte, compressed bool, encoding string) ([]byte, error) {
	if !compressed {
		return payload, nil
	}
	var reader io.ReadCloser
	var err error
	switch strings.ToLower(encoding) {
	case "gzip":
		reader, err = gzip.NewReader(bytes.NewReader(payload))
	case "deflate":
		reader, err = zlib.NewReader(bytes.NewReader(payload))
	case "zstd":
		var decoder *zstd.Decoder
		decoder, err = zstd.NewReader(bytes.NewReader(payload), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxDecodedBody))
		if err == nil {
			reader = decoder.IOReadCloser()
		}
	default:
		return nil, errors.New("GRPC_COMPRESSION_UNSUPPORTED")
	}
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	body, err := io.ReadAll(io.LimitReader(reader, maxDecodedBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxDecodedBody {
		return nil, errors.New("GRPC_DECODED_BODY_TOO_LARGE")
	}
	return body, nil
}
