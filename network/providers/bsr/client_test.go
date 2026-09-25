package bsr

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"testing"
)

func TestDownloadedEnvelopePreservesReferenceAndModulePins(t *testing.T) {
	c, err := New("https://registry.example.test")
	if err != nil {
		t.Fatal(err)
	}
	envelope := c.message("DumpDescriptionsFile")
	envelope.Set(field(envelope, "reference"), protoreflect.ValueOfString("release/test"))
	envelope.Mutable(field(envelope, "module_commit")).Map().Set(protoreflect.ValueOfString("app.search").MapKey(), protoreflect.ValueOfString("sha-123"))
	envelope.Mutable(field(envelope, "failed_modules")).Map().Set(protoreflect.ValueOfString("missing").MapKey(), protoreflect.ValueOfString("not published"))
	list := envelope.Mutable(field(envelope, "file_descriptor_protos")).List()
	value := list.NewElement()
	fd := &descriptorpb.FileDescriptorProto{Name: proto.String("example.proto"), Package: proto.String("example"), Syntax: proto.String("proto3")}
	encoded, _ := proto.Marshal(fd)
	if err = proto.Unmarshal(encoded, value.Message().Interface()); err != nil {
		t.Fatal(err)
	}
	list.Append(value)
	raw, _ := proto.Marshal(envelope)
	snapshot, err := c.parse(raw, "release/test")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ModuleCommits["app.search"] != "sha-123" || snapshot.FailedModules["missing"] != "not published" || len(snapshot.Descriptors.File) != 1 {
		t.Fatal("lost descriptor provenance")
	}
	if _, err = c.parse(raw, "master"); err == nil {
		t.Fatal("wrong branch accepted")
	}
}
func TestNoSilentTLSBypass(t *testing.T) {
	if _, err := New("http://registry.example.test"); err == nil {
		t.Fatal("silent HTTP downgrade")
	}
	if _, err := New("https://user:secret@registry.example.test"); err == nil {
		t.Fatal("credentials in URL")
	}
}
