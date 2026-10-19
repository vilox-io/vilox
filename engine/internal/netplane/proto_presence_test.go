package netplane

import (
	"bytes"
	"context"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

func TestClearAbsentDescendantPreservesPresenceAndOtherOneofMember(t *testing.T) {
	schemas, err := CompileProto(context.Background(), map[string]string{"value.proto": `syntax="proto2"; package clear;
message Child { optional string label = 1; optional int32 retained = 2; optional Child nested = 3; }
message Outer { optional Child child = 1; oneof choice { Child selected = 2; string other = 3; } }`}, []string{"value.proto"})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{nil, {0x1a, 0x01, 'x', 0xa0, 0x06, 0x07}} {
		for _, path := range [][]string{{"child", "label"}, {"child", "nested", "label"}, {"selected", "label"}} {
			wire, err := schemas.Patch("clear.Outer", raw, []Patch{{Path: path, Op: "clear"}})
			if err != nil || !bytes.Equal(wire, raw) {
				t.Fatalf("absent clear changed presence/oneof/unknown wire: path=%v before=%x after=%x err=%v", path, raw, wire, err)
			}
		}
	}
	if _, err = schemas.Patch("clear.Outer", nil, []Patch{{Path: []string{"child", "unknown_field"}, Op: "clear"}}); err == nil {
		t.Fatal("an absent parent hid an invalid descriptor path")
	}
}

func TestClearExistingChildRetainsParentAndUntouchedFields(t *testing.T) {
	schemas, err := CompileProto(context.Background(), map[string]string{"value.proto": `syntax="proto3"; package clear;
message Child { optional string label = 1; optional int32 retained = 2; }
message Outer { Child child = 1; }`}, []string{"value.proto"})
	if err != nil {
		t.Fatal(err)
	}
	// label has explicit empty-string presence; retained is 7, unknown field 100 is 9.
	raw := []byte{0x0a, 0x07, 0x0a, 0x00, 0x10, 0x07, 0xa0, 0x06, 0x09}
	wire, err := schemas.Patch("clear.Outer", raw, []Patch{{Path: []string{"child", "label"}, Op: "clear"}})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := schemas.Files.FindDescriptorByName("clear.Outer")
	m := dynamicpb.NewMessage(d.(protoreflect.MessageDescriptor))
	if err = proto.Unmarshal(wire, m); err != nil {
		t.Fatal(err)
	}
	childField := m.Descriptor().Fields().ByName("child")
	child := m.Get(childField).Message()
	if !m.Has(childField) || child.Has(child.Descriptor().Fields().ByName("label")) || child.Get(child.Descriptor().Fields().ByName("retained")).Int() != 7 || !bytes.Equal(child.GetUnknown(), []byte{0xa0, 0x06, 0x09}) {
		t.Fatal("clear changed more than the selected field", m)
	}
	// proto3 absent-parent clearing is also a no-op.
	if empty, err := schemas.Patch("clear.Outer", nil, []Patch{{Path: []string{"child", "label"}, Op: "clear"}}); err != nil || len(empty) != 0 {
		t.Fatal("proto3 absent parent was materialized", empty, err)
	}
}
