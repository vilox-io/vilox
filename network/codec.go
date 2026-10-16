package network

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

const MaxMessage = 8 << 20

type Registry struct {
	Files      *protoregistry.Files
	Types      *dynamicpb.Types
	Hash       string
	descriptor []byte
}

func LoadSchema(name string) (*Registry, error) {
	var set descriptorpb.FileDescriptorSet
	if strings.HasSuffix(name, ".proto") || strings.HasSuffix(name, ".json") {
		roots := []string{filepath.Dir(name)}
		inputs := []string{filepath.Base(name)}
		if strings.HasSuffix(name, ".json") {
			var spec struct {
				Format string   `json:"format"`
				Roots  []string `json:"roots"`
				Files  []string `json:"files"`
			}
			b, err := os.ReadFile(name)
			if err != nil {
				return nil, err
			}
			if err = json.Unmarshal(b, &spec); err != nil {
				return nil, err
			}
			if spec.Format != "vilox-proto-source" || len(spec.Roots) == 0 || len(spec.Files) == 0 {
				return nil, fmt.Errorf("invalid proto source manifest")
			}
			roots = spec.Roots
			inputs = spec.Files
		}
		compiler := protocompile.Compiler{Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{ImportPaths: roots})}
		files, err := compiler.Compile(context.Background(), inputs...)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		var add func(protoreflect.FileDescriptor)
		add = func(f protoreflect.FileDescriptor) {
			if seen[f.Path()] {
				return
			}
			seen[f.Path()] = true
			for i := 0; i < f.Imports().Len(); i++ {
				add(f.Imports().Get(i).FileDescriptor)
			}
			set.File = append(set.File, protodesc.ToFileDescriptorProto(f))
		}
		for _, f := range files {
			add(f)
		}
	} else {
		data, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		if len(data) > 128<<20 {
			return nil, fmt.Errorf("descriptor exceeds limit")
		}
		if err = proto.Unmarshal(data, &set); err != nil {
			return nil, err
		}
	}
	return registryFromSet(&set)
}

// LoadCompiledDescriptor never compiles source. The offline caller owns and
// verifies these frozen bytes; live LoadSchema uses the same registry constructor.
func LoadCompiledDescriptor(data []byte) (*Registry, error) {
	if len(data) == 0 || len(data) > 128<<20 {
		return nil, fmt.Errorf("compiled descriptor is empty or exceeds limit")
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &set); err != nil {
		return nil, err
	}
	if len(set.File) == 0 {
		return nil, fmt.Errorf("compiled descriptor graph is empty")
	}
	return registryFromSet(&set)
}

func registryFromSet(set *descriptorpb.FileDescriptorSet) (*Registry, error) {
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, err
	}
	encoded, err := (proto.MarshalOptions{Deterministic: true}).Marshal(set)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(encoded)
	return &Registry{Files: files, Types: dynamicpb.NewTypes(files), Hash: hex.EncodeToString(hash[:]), descriptor: encoded}, nil
}

// ExportDescriptor freezes the complete compiled graph, including imported types.
// An existing destination is never replaced.
func (r *Registry) ExportDescriptor(destination string) error {
	if r == nil || len(r.descriptor) == 0 || len(r.descriptor) > 128<<20 {
		return fmt.Errorf("compiled descriptor is unavailable or exceeds the limit")
	}
	if !filepath.IsAbs(destination) {
		return fmt.Errorf("descriptor destination must be absolute")
	}
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	written, writeErr := file.Write(r.descriptor)
	if writeErr == nil && written != len(r.descriptor) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil {
		_ = os.Remove(destination)
		return writeErr
	}
	if closeErr != nil {
		_ = os.Remove(destination)
		return closeErr
	}
	return nil
}

func (r *Registry) message(method string, request bool) (*dynamicpb.Message, error) {
	if r == nil {
		return nil, fmt.Errorf("no schema loaded")
	}
	full := strings.Replace(strings.TrimPrefix(method, "/"), "/", ".", 1)
	d, err := r.Files.FindDescriptorByName(protoreflect.FullName(full))
	if err != nil {
		return nil, err
	}
	m, ok := d.(protoreflect.MethodDescriptor)
	if !ok {
		return nil, fmt.Errorf("not an RPC method: %s", method)
	}
	if request {
		return dynamicpb.NewMessage(m.Input()), nil
	}
	return dynamicpb.NewMessage(m.Output()), nil
}

func (r *Registry) Streaming(method string) (bool, error) {
	if r == nil {
		return false, fmt.Errorf("no schema loaded")
	}
	full := strings.Replace(strings.TrimPrefix(method, "/"), "/", ".", 1)
	d, err := r.Files.FindDescriptorByName(protoreflect.FullName(full))
	if err != nil {
		return false, err
	}
	m, ok := d.(protoreflect.MethodDescriptor)
	if !ok {
		return false, fmt.Errorf("not an RPC method")
	}
	return m.IsStreamingClient() || m.IsStreamingServer(), nil
}

func (r *Registry) Encode(method string, body json.RawMessage, request bool) ([]byte, error) {
	msg, err := r.message(method, request)
	if err != nil {
		return nil, err
	}
	if err = (protojson.UnmarshalOptions{Resolver: r.Types, DiscardUnknown: false}).Unmarshal(body, msg); err != nil {
		return nil, err
	}
	data, err := proto.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxMessage {
		return nil, fmt.Errorf("message exceeds limit")
	}
	result := make([]byte, 5+len(data))
	binary.BigEndian.PutUint32(result[1:5], uint32(len(data)))
	copy(result[5:], data)
	return result, nil
}

func (r *Registry) Decode(method string, data []byte, encoding string, request bool) (json.RawMessage, error) {
	var messages []json.RawMessage
	for len(data) > 0 {
		if len(data) < 5 {
			return nil, fmt.Errorf("truncated gRPC header")
		}
		flag := data[0]
		n := int(binary.BigEndian.Uint32(data[1:5]))
		if n > MaxMessage {
			return nil, fmt.Errorf("message exceeds limit")
		}
		if n > len(data)-5 {
			return nil, fmt.Errorf("truncated gRPC message")
		}
		body := data[5 : 5+n]
		data = data[5+n:]
		if flag == 1 {
			if encoding != "gzip" {
				return nil, fmt.Errorf("unsupported gRPC compression %q", encoding)
			}
			gz, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			body, err = io.ReadAll(io.LimitReader(gz, MaxMessage+1))
			gz.Close()
			if err != nil {
				return nil, err
			}
			if len(body) > MaxMessage {
				return nil, fmt.Errorf("decompressed message exceeds limit")
			}
		} else if flag != 0 {
			return nil, fmt.Errorf("invalid gRPC compression flag")
		}
		msg, err := r.message(method, request)
		if err != nil {
			return nil, err
		}
		if err = (proto.UnmarshalOptions{Resolver: r.Types}).Unmarshal(body, msg); err != nil {
			return nil, err
		}
		j, err := (protojson.MarshalOptions{Resolver: r.Types, EmitDefaultValues: true}).Marshal(msg)
		if err != nil {
			return nil, err
		}
		messages = append(messages, j)
	}
	if len(messages) == 1 {
		return messages[0], nil
	}
	return json.Marshal(messages)
}

func (r *Registry) DecodeMetadata(headers http.Header, types map[string]string) map[string]any {
	out := map[string]any{}
	for key, name := range types {
		values := headers.Values(key)
		if len(values) == 0 {
			continue
		}
		items := []any{}
		for _, value := range values {
			var err error
			var decoded []byte
			raw, e := base64.RawStdEncoding.DecodeString(strings.TrimRight(value, "="))
			err = e
			if err == nil && r == nil {
				err = fmt.Errorf("no schema loaded")
			}
			if err == nil {
				typ, e := r.Types.FindMessageByName(protoreflect.FullName(name))
				err = e
				if err == nil {
					msg := typ.New().Interface()
					err = proto.Unmarshal(raw, msg)
					if err == nil {
						decoded, err = (protojson.MarshalOptions{Resolver: r.Types, EmitDefaultValues: true}).Marshal(msg)
					}
				}
			}
			if err != nil {
				items = append(items, map[string]string{"error": err.Error(), "messageType": name})
			} else {
				items = append(items, json.RawMessage(decoded))
			}
		}
		out[key] = items
	}
	return out
}
