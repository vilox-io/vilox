// Package netplane holds the protocol helpers the Bilibili plugin needs. It is
// the plugin's private copy of the base codec surface, so Engine internals can
// change without breaking the installed plugin build.
package netplane

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

type Schemas struct{ Files *protoregistry.Files }

func CompileProto(ctx context.Context, sources map[string]string, roots []string) (*Schemas, error) {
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
	fs, err := compiler.Compile(ctx, roots...)
	if err != nil {
		return nil, err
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
	files, err := protodesc.NewFiles(set)
	return &Schemas{Files: files}, err
}

func DescriptorSet(data []byte) (*Schemas, error) {
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &set); err != nil {
		return nil, err
	}
	if len(set.File) == 0 {
		return nil, errors.New("PROTO_DESCRIPTOR_FILES_REQUIRED")
	}
	files, err := protodesc.NewFiles(&set)
	return &Schemas{Files: files}, err
}
