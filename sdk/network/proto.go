package network

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bufbuild/protocompile"
	"github.com/vilox-io/vilox/sdk/protodescriptor"
	"github.com/vilox-io/vilox/sdk/types"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"io"
	"path"
	"strings"
)

type Schemas struct{ Files *protoregistry.Files }

func CompileProto(ctx context.Context, sources map[string]string, roots []string) (*Schemas, error) {
	return compileProtoSources(ctx, sources, roots)
}

// LoadProto accepts one frozen schema closure: text sources with roots, or an
// encoded FileDescriptorSet.
func LoadProto(ctx context.Context, sources map[string]string, roots []string, descriptorBase64 string) (*Schemas, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if descriptorBase64 == "" {
		return CompileProto(ctx, sources, roots)
	}
	if len(sources) != 0 || len(roots) != 0 {
		return nil, errors.New("PROTO_SCHEMA_MODE_CONFLICT")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(descriptorBase64)
	if err != nil || base64.StdEncoding.EncodeToString(data) != descriptorBase64 {
		return nil, errors.New("PROTO_DESCRIPTOR_BASE64_INVALID")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return DescriptorSet(data)
}

func compileProtoSources(ctx context.Context, sources map[string]string, roots []string) (*Schemas, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for n := range sources {
		if !canonicalProtoPath(n) {
			return nil, errors.New("schema import outside frozen asset closure")
		}
	}
	for _, root := range roots {
		if !canonicalProtoPath(root) {
			return nil, errors.New("schema import outside frozen asset closure")
		}
	}
	if len(sources) == 0 {
		return nil, errors.New("PROTO_SCHEMA_SOURCES_REQUIRED")
	}
	if len(roots) == 0 {
		return nil, errors.New("PROTO_SCHEMA_ROOTS_REQUIRED")
	}
	for _, root := range roots {
		if _, ok := sources[root]; !ok {
			return nil, fmt.Errorf("frozen schema import missing: %s", root)
		}
	}
	compiler := protocompile.Compiler{MaxParallelism: 1, Resolver: &protocompile.SourceResolver{Accessor: func(n string) (io.ReadCloser, error) {
		v, ok := sources[n]
		if !ok {
			return nil, fmt.Errorf("frozen schema import missing: %s", n)
		}
		return io.NopCloser(strings.NewReader(v)), nil
	}}}
	fs, e := compiler.Compile(ctx, roots...)
	if e != nil {
		return nil, e
	}
	set := &descriptorpb.FileDescriptorSet{}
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
	for _, f := range fs {
		add(f)
	}
	files, e := protodesc.NewFiles(set)
	return &Schemas{files}, e
}

func canonicalProtoPath(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	if len(name) >= 2 && name[1] == ':' && ((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= 'A' && name[0] <= 'Z')) {
		return false
	}
	return path.Clean(name) == name && !strings.HasPrefix(name, "../")
}

func DescriptorSet(b []byte) (*Schemas, error) {
	f, e := protodescriptor.Parse(b)
	if e != nil {
		return nil, e
	}
	return &Schemas{f}, nil
}

// Patch is the generated protocol DTO. The network implementation does not maintain a second patch contract.
type Patch = types.ProtoPatch

func requireExplicitOneofSwitch(target protoreflect.Message, field protoreflect.FieldDescriptor, operation string) error {
	if one := field.ContainingOneof(); one != nil && !one.IsSynthetic() {
		active := target.WhichOneof(one)
		if active != nil && active.Number() != field.Number() && operation != "switchOneof" {
			return errors.New("oneof change requires switchOneof")
		}
	}
	return nil
}

func (s *Schemas) PatchMessage(message string, raw []byte, patches []Patch) (proto.Message, error) {
	d, e := s.Files.FindDescriptorByName(protoreflect.FullName(message))
	if e != nil {
		return nil, e
	}
	md, ok := d.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, errors.New("descriptor is not a message")
	}
	m := dynamicpb.NewMessage(md)
	if e = proto.Unmarshal(raw, m); e != nil {
		return nil, e
	}
	for _, p := range patches {
		if len(p.Path) == 0 {
			return nil, errors.New("empty patch path")
		}
		target := m.ProtoReflect()
		absentParent := false
		for _, part := range p.Path[:len(p.Path)-1] {
			field := target.Descriptor().Fields().ByName(protoreflect.Name(part))
			if field == nil || field.Message() == nil || field.IsList() || field.IsMap() {
				return nil, errors.New("patch path must traverse singular messages")
			}
			if p.Op == "clear" {
				// Get on an absent message is read-only. Continue validating the
				// descriptor path without materializing presence or switching an
				// enclosing oneof merely to clear a descendant that does not exist.
				absentParent = absentParent || !target.Has(field)
				target = target.Get(field).Message()
			} else {
				// Mutable can switch an enclosing oneof before reaching the leaf.
				if err := requireExplicitOneofSwitch(target, field, p.Op); err != nil {
					return nil, err
				}
				target = target.Mutable(field).Message()
			}
		}
		field := target.Descriptor().Fields().ByName(protoreflect.Name(p.Path[len(p.Path)-1]))
		if field == nil {
			return nil, errors.New("unknown patch field")
		}
		switch p.Op {
		case "clear":
			if !absentParent {
				target.Clear(field)
			}
		case "set", "switchOneof":
			if err := requireExplicitOneofSwitch(target, field, p.Op); err != nil {
				return nil, err
			}
			value := p.Value
			if !json.Valid(value) {
				return nil, errors.New("patch value must be valid JSON")
			}
			object := []byte(`{"` + field.JSONName() + `":` + string(value) + `}`)
			scratch := dynamicpb.NewMessage(target.Descriptor())
			if e = (protojson.UnmarshalOptions{Resolver: dynamicpb.NewTypes(s.Files)}).Unmarshal(object, scratch); e != nil {
				return nil, e
			}
			if !scratch.Has(field) && string(value) != "null" {
				if field.HasPresence() {
					return nil, errors.New("patch failed explicit presence")
				}
			}
			if string(value) == "null" {
				return nil, errors.New("use clear to remove presence")
			}
			target.Set(field, scratch.Get(field))
		default:
			return nil, errors.New("unknown patch operation")
		}
	}
	return m, nil
}

func (s *Schemas) FromJSON(message string, body []byte) ([]byte, error) {
	descriptor, e := s.Files.FindDescriptorByName(protoreflect.FullName(message))
	if e != nil {
		return nil, e
	}
	md, ok := descriptor.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, errors.New("descriptor is not a message")
	}
	value := dynamicpb.NewMessage(md)
	if e = (protojson.UnmarshalOptions{Resolver: dynamicpb.NewTypes(s.Files)}).Unmarshal(body, value); e != nil {
		return nil, e
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(value)
}

func (s *Schemas) ToJSON(message string, body []byte) ([]byte, error) {
	return s.toJSON(message, body, false)
}

func (s *Schemas) toJSON(message string, body []byte, defaultValues bool) ([]byte, error) {
	descriptor, err := s.Files.FindDescriptorByName(protoreflect.FullName(message))
	if err != nil {
		return nil, err
	}
	md, ok := descriptor.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, errors.New("descriptor is not a message")
	}
	value := dynamicpb.NewMessage(md)
	if err := proto.Unmarshal(body, value); err != nil {
		return nil, err
	}
	return (protojson.MarshalOptions{UseProtoNames: true, Indent: "  ", EmitDefaultValues: defaultValues, Resolver: dynamicpb.NewTypes(s.Files)}).Marshal(value)
}
