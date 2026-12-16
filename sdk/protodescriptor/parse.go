// Package protodescriptor parses frozen protobuf descriptors without depending
// on Engine network sessions, devices, or protocol execution.
package protodescriptor

import (
	"errors"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

func Parse(data []byte) (*protoregistry.Files, error) {
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &set); err != nil {
		return nil, err
	}
	if len(set.File) == 0 {
		return nil, errors.New("PROTO_DESCRIPTOR_FILES_REQUIRED")
	}
	return protodesc.NewFiles(&set)
}
