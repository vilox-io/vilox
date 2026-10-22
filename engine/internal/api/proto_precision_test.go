package api

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"encoding/json"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"testing"
)

func TestProtoPatchIntegerSurvivesRequestDecodeAndPersistence(t *testing.T) {
	// Exercise the same API envelope, generic params, generated DTO and stored
	// rule round-trip as network.edit/apply, before protobuf serialization.
	wire := []byte(`{"method":"network.edit","workspaceId":"one","params":{"rules":[{"id":"big","action":"patch","patches":[{"path":["id"],"op":"set","value":9007199254740993}]}]}}`)
	var request contracts.APIRequest
	decoder := json.NewDecoder(bytes.NewReader(wire))
	decoder.UseNumber()
	if err := decoder.Decode(&request); err != nil {
		t.Fatal(err)
	}
	rules, err := decodeParams[[]netplane.Rule](request.Params["rules"])
	if err != nil {
		t.Fatal(err)
	}
	stored, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(stored, &rules); err != nil {
		t.Fatal(err)
	}
	schemas, err := netplane.CompileProto(context.Background(), map[string]string{"id.proto": `syntax="proto3"; package precision; message Value { int64 id = 1; }`}, []string{"id.proto"})
	if err != nil {
		t.Fatal(err)
	}
	patched, err := schemas.Patch("precision.Value", nil, rules[0].Patches)
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := schemas.Files.FindDescriptorByName("precision.Value")
	if err != nil {
		t.Fatal(err)
	}
	message := dynamicpb.NewMessage(descriptor.(protoreflect.MessageDescriptor))
	if err := proto.Unmarshal(patched, message); err != nil {
		t.Fatal(err)
	}
	if actual := message.Get(message.Descriptor().Fields().ByName("id")).Int(); actual != 9007199254740993 {
		t.Fatal("integer changed across RPC and wire encoding", actual)
	}
}
