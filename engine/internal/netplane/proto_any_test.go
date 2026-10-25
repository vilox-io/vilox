package netplane

import (
	"bytes"
	"context"
	"testing"
)

func TestFrozenProtoClosureResolvesAnyWithoutGlobalRegistration(t *testing.T) {
	schemas, err := CompileProto(context.Background(), map[string]string{
		"google/protobuf/any.proto": `syntax="proto3";package google.protobuf;message Any{string type_url=1;bytes value=2;}`,
		"inner.proto":               `syntax="proto3";package fixture;message Inner{int64 creative_id=1;}`,
		"envelope.proto":            `syntax="proto3";package fixture;import "google/protobuf/any.proto";import "inner.proto";message Envelope{google.protobuf.Any payload=1;}`,
	}, []string{"envelope.proto"})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := schemas.FromJSON("fixture.Envelope", []byte(`{"payload":{"@type":"type.googleapis.com/fixture.Inner","creativeId":"9007199254740993"}}`))
	if err != nil {
		t.Fatal("Any lookup escaped or ignored the frozen descriptor closure", err)
	}
	value, err := schemas.ToJSON("fixture.Envelope", wire)
	if err != nil || !bytes.Contains(value, []byte(`"creative_id"`)) || !bytes.Contains(value, []byte(`"9007199254740993"`)) {
		t.Fatal(string(value), err)
	}
}
