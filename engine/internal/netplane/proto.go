package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/protodescriptor"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bufbuild/protocompile"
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
	"time"
)

type Schemas struct{ Files *protoregistry.Files }

var protoCompilers = make(chan struct{}, 2)
var protoCompileMemory = newCaptureMemory(128<<20, 128<<20)

// Input limits and conservative descriptor/AST reservations bound admitted
// compiler work. The charge covers both compilation and retained descriptors;
// it is not a claim that source bytes measure exact Go heap usage.
func protoSchemaCharge(sources map[string]string, roots []string, descriptorBase64 string) (int, error) {
	if descriptorBase64 != "" {
		if sources != nil || roots != nil {
			return 0, errors.New("PROTO_SCHEMA_SOURCE_EXCLUSIVE")
		}
		if len(descriptorBase64) > base64.StdEncoding.EncodedLen(16<<20) {
			return 0, errors.New("PROTO_SCHEMA_BUDGET_EXCEEDED")
		}
		charge := 1<<20 + base64.StdEncoding.DecodedLen(len(descriptorBase64))*64 + 32<<10
		if charge > 128<<20 {
			return 0, errors.New("PROTO_SCHEMA_BUDGET_EXCEEDED")
		}
		return charge, nil
	}
	if len(sources) == 0 || len(sources) > 256 || len(roots) == 0 || len(roots) > 256 {
		return 0, errors.New("PROTO_SCHEMA_BUDGET_EXCEEDED")
	}
	charge := 1 << 20
	for name, source := range sources {
		if len(source) > 16<<20 || len(name) > 4096 {
			return 0, errors.New("PROTO_SCHEMA_BUDGET_EXCEEDED")
		}
		charge += (len(name)+len(source))*64 + 32<<10
		if charge > 128<<20 {
			return 0, errors.New("PROTO_SCHEMA_BUDGET_EXCEEDED")
		}
	}
	for _, root := range roots {
		if len(root) > 4096 {
			return 0, errors.New("PROTO_SCHEMA_BUDGET_EXCEEDED")
		}
	}
	return charge, nil
}

func CompileProto(ctx context.Context, sources map[string]string, roots []string) (*Schemas, error) {
	charge, err := protoSchemaCharge(sources, roots, "")
	if err != nil {
		return nil, err
	}
	return withProtoAdmission(ctx, charge, func(ctx context.Context) (*Schemas, error) {
		return compileProtoSources(ctx, sources, roots)
	})
}

// LoadProto accepts one frozen schema closure: text sources with roots, or an
// encoded FileDescriptorSet. Both consume the same bounded loader admission.
func LoadProto(ctx context.Context, sources map[string]string, roots []string, descriptorBase64 string) (*Schemas, error) {
	if descriptorBase64 == "" {
		return CompileProto(ctx, sources, roots)
	}
	charge, err := protoSchemaCharge(sources, roots, descriptorBase64)
	if err != nil {
		return nil, err
	}
	return withProtoAdmission(ctx, charge, func(ctx context.Context) (*Schemas, error) {
		data, err := base64.StdEncoding.Strict().DecodeString(descriptorBase64)
		if err != nil || base64.StdEncoding.EncodeToString(data) != descriptorBase64 {
			return nil, errors.New("PROTO_DESCRIPTOR_BASE64_INVALID")
		}
		if len(data) > 16<<20 {
			return nil, errors.New("PROTO_SCHEMA_BUDGET_EXCEEDED")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return DescriptorSet(data)
	})
}

func withProtoAdmission(ctx context.Context, charge int, load func(context.Context) (*Schemas, error)) (*Schemas, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	select {
	case protoCompilers <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-protoCompilers }()
	if !protoCompileMemory.acquire("compiler", charge) {
		return nil, errors.New("PROTO_COMPILE_MEMORY_BUDGET_EXCEEDED")
	}
	defer protoCompileMemory.release("compiler", charge)
	schemas, err := load(ctx)
	if err == nil {
		err = ctx.Err()
	}
	return schemas, err
}

func compileProtoSources(ctx context.Context, sources map[string]string, roots []string) (*Schemas, error) {
	for n := range sources {
		if path.Clean(n) != n || strings.HasPrefix(n, "/") || strings.HasPrefix(n, "../") || strings.Contains(n, "\\") {
			return nil, errors.New("schema import outside frozen asset closure")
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
func DescriptorSet(b []byte) (*Schemas, error) {
	f, e := protodescriptor.Parse(b)
	if e != nil {
		return nil, e
	}
	return &Schemas{f}, nil
}

// Patch is the generated protocol DTO. The network implementation does not maintain a second patch contract.
type Patch = contracts.ProtoPatch

func requireExplicitOneofSwitch(target protoreflect.Message, field protoreflect.FieldDescriptor, operation string) error {
	if one := field.ContainingOneof(); one != nil && !one.IsSynthetic() {
		active := target.WhichOneof(one)
		if active != nil && active.Number() != field.Number() && operation != "switchOneof" {
			return errors.New("oneof change requires switchOneof")
		}
	}
	return nil
}

func (s *Schemas) Patch(message string, raw []byte, patches []Patch) ([]byte, error) {
	value, err := s.patchMessage(message, raw, patches)
	if err != nil {
		return nil, err
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(value)
}

func (s *Schemas) patchMessage(message string, raw []byte, patches []Patch) (proto.Message, error) {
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
