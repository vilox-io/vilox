package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/netplane/bilibili"
	"google.golang.org/protobuf/encoding/protowire"
)

func details(t *testing.T, input bilibili.FlowDecodeInput) bilibili.FlowDetails {
	t.Helper()
	result, err := flowDecode(context.Background(), mustJSON(t, input), "")
	if err != nil {
		t.Fatal(err)
	}
	if result.FlowID != input.Flow.FlowID {
		t.Fatalf("flow identity changed: %+v", result)
	}
	schemaBytes, err := os.ReadFile("../../../../../../extensions/bilibili/flow.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(schemaBytes, &schema); err != nil {
		t.Fatal(err)
	}
	if err := contracts.ValidateJSONSchema(schema, result); err != nil {
		t.Fatalf("output violates declared extension schema: %v; result=%s", err, mustJSON(t, result))
	}
	return result
}

func testFlow(url string, body []byte) bilibili.FlowDecodeInput {
	return bilibili.FlowDecodeInput{
		Flow:     contracts.Flow{FlowID: "flow-one", URL: url, Method: "POST", Lifecycle: "closed", RequestBodyRef: "evidence-request", RequestHash: digest.Hash(body)},
		Payloads: map[string][]byte{"evidence-request": body},
	}
}

func TestFlowDetailsGRPCAndFoldedMetadataUseTheSameEvidence(t *testing.T) {
	// TargetPath.target_paths=["one"], independently fixed wire.
	frame := []byte{0, 0, 0, 0, 5, 0x0a, 3, 'o', 'n', 'e'}
	input := testFlow("https://offline.invalid/bilibili.broadcast.v1.Broadcast/Subscribe", frame)
	input.Flow.Grpc = true
	input.Flow.ResponseBodyRef = "evidence-response"
	input.Payloads["evidence-response"] = []byte{0, 0, 0, 0, 0}
	input.Flow.ResponseHeaders = map[string]string{"x-bili-fawkes-resp-bin": "CgI0Mg", "grpc-status": "0"}
	result := details(t, input)
	if result.Status != "decoded" || len(result.Sections) != 3 {
		t.Fatalf("details=%s", mustJSON(t, result))
	}
	var request map[string]any
	if err := json.Unmarshal(result.Sections[1].Data, &request); err != nil {
		t.Fatal(err)
	}
	if request["messageType"] != "bilibili.broadcast.v1.TargetPath" || !strings.Contains(string(result.Sections[1].Data), `"target_paths":["one"]`) {
		t.Fatalf("request detail=%s", result.Sections[1].Data)
	}
	if result.Sections[1].EvidenceIDs[0] != "evidence-request" || result.Sections[2].EvidenceIDs[0] != "evidence-response" {
		t.Fatalf("evidence ownership changed=%+v", result.Sections)
	}
}

func TestFlowDetailsPreserveUnsupportedPartialAndInvalidInput(t *testing.T) {
	input := testFlow("https://offline.invalid/bilibili.broadcast.v1.Broadcast/Subscribe", []byte{0, 0, 0, 0, 9, 1})
	input.Flow.Grpc = true
	result := details(t, input)
	if result.Sections[0].Status != "error" || result.Sections[0].Error.Code != "INVALID_PAYLOAD" {
		t.Fatalf("bad frame=%s", mustJSON(t, result))
	}
	input.Flow.Lifecycle = "open"
	result = details(t, input)
	if result.Status != "partial" || result.Sections[0].Error.Code != "INCOMPLETE_FLOW" || result.Sections[0].Data != nil {
		t.Fatalf("open flow decoded a fragment=%s", mustJSON(t, result))
	}
	input.Flow.Lifecycle = "closed"
	delete(input.Payloads, "evidence-request")
	result = details(t, input)
	if result.Sections[0].Error.Code != "PAYLOAD_REQUIRED" {
		t.Fatalf("missing evidence=%s", mustJSON(t, result))
	}
	input.Payloads["evidence-foreign"] = []byte("private")
	if _, err := flowDecode(context.Background(), mustJSON(t, input), ""); err == nil || !strings.Contains(err.Error(), "PAYLOAD_NOT_FROM_FLOW") {
		t.Fatalf("foreign evidence accepted: %v", err)
	}
	delete(input.Payloads, "evidence-foreign")
	input.Payloads["evidence-request"] = []byte("different bytes")
	result = details(t, input)
	if result.Sections[0].Error.Code != "PAYLOAD_IDENTITY_MISMATCH" || result.Sections[0].Status != "error" {
		t.Fatalf("wrong payload=%s", mustJSON(t, result))
	}
}

func TestFlowDetailsUseHTTPDecodedEvidenceAndImportedDescriptor(t *testing.T) {
	compiled := invoke(t, "schema compile", map[string]any{"sources": map[string]string{"api.proto": `syntax="proto3";package demo;message Item {string name=1;}service API {rpc Get(Item) returns(Item);}`}, "roots": []string{"api.proto"}})
	var descriptor []byte
	if err := json.Unmarshal(mustJSON(t, compiled["descriptorBase64"]), &descriptor); err != nil {
		t.Fatal(err)
	}
	frame := []byte{0, 0, 0, 0, 3, 0x0a, 1, 'x'}
	input := testFlow("https://offline.invalid/demo.API/Get", []byte("HTTP compressed evidence"))
	input.DescriptorBase64 = descriptor
	input.Flow.Grpc = true
	input.Flow.RequestContentEncoding = "gzip"
	input.Flow.RequestDecodedBodyRef = "evidence-decoded"
	input.Payloads["evidence-decoded"] = frame
	result := details(t, input)
	if result.Sections[0].Status != "decoded" || result.Sections[0].EvidenceIDs[0] != "evidence-decoded" || !strings.Contains(string(result.Sections[0].Data), `"name":"x"`) {
		t.Fatalf("descriptor + decoded evidence=%s", mustJSON(t, result))
	}
	input.Flow.RequestDecodedBodyRef = ""
	delete(input.Payloads, "evidence-decoded")
	result = details(t, input)
	if result.Sections[0].Error.Code != "HTTP_DECODED_PAYLOAD_REQUIRED" {
		t.Fatalf("HTTP encoding silently passed into protobuf=%s", mustJSON(t, result))
	}
}

func TestFlowDetailsNeuronAndAdvertisingKeepEveryReportedItem(t *testing.T) {
	event := []byte{0x0a, 0x0c, 's', 'a', 'm', 'p', 'l', 'e', '.', 'c', 'l', 'i', 'c', 'k', 0x40, 0x81, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x10, 0x48, 2, 0x6a, 13, 0x0a, 4, 'e', 'p', 'i', 'd', 0x12, 5, '9', '6', '8', '5', '2'}
	frame := append([]byte("RDIO\x00\x00\x00\x28\x45"), event...)
	body := append(append([]byte{}, frame...), frame[:len(frame)-1]...)
	input := testFlow("https://dataflow.biliapi.com/log/mobile", body)
	input.NeuronQuery = &bilibili.NeuronQuery{EventID: "sample.click", ExtendedFields: map[string]string{"epid": "96852"}}
	result := details(t, input)
	if result.Status != "partial" || result.Sections[0].Kind != "neuron" || !strings.Contains(string(result.Sections[0].Data), `"count":1`) || !strings.Contains(string(result.Sections[0].Data), `"complete":false`) {
		t.Fatalf("Neuron=%s", mustJSON(t, result))
	}
	input = testFlow("https://cm.bilibili.com/cm/api/fees/wise", []byte(`{"uploads":[{"creative_id":"one"},{"creative_id":"two"}],"batch_id":"batch"}`))
	result = details(t, input)
	if result.Status != "decoded" || result.Sections[0].Kind != "advertising" || !strings.Contains(string(result.Sections[0].Data), `"creative_id":"two"`) || !strings.Contains(string(result.Sections[0].Data), `"batch_id":"batch"`) {
		t.Fatalf("billing reports were dropped=%s", mustJSON(t, result))
	}
	input = testFlow("https://btp.bilibili.co/html/click.html?request_id=one&request_id=two", nil)
	result = details(t, input)
	if result.Status != "decoded" || !strings.Contains(string(result.Sections[0].Data), `"request_id":["one","two"]`) {
		t.Fatalf("monitor query lost duplicates=%s", mustJSON(t, result))
	}
}

func TestFlowDetailsMossKeepsUnknownAnyAsOpaqueData(t *testing.T) {
	schemas, err := registry(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := bilibili.NewProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := p.Encode("bilibili.broadcast.v1.BroadcastFrame", json.RawMessage(`{"options":{"sequence":"7"},"target_path":"/demo/Watch","body":{"@type":"example/bilibili.broadcast.v1.TargetPath","target_paths":["one"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	body, err := netplane.EncodeUnary(frame, "gzip")
	if err != nil {
		t.Fatal(err)
	}
	input := testFlow("https://broadcast.invalid/sub?platform=web", body)
	input.Flow.Grpc, input.Flow.GrpcStatus = true, "8"
	input.Flow.RequestHeaders = map[string]string{"grpc-encoding": "gzip"}
	result := details(t, input)
	if result.Status != "decoded" || result.Sections[1].Kind != "moss" || !strings.Contains(string(result.Sections[1].Data), `"target_paths":["one"]`) {
		t.Fatalf("Moss flow=%s", mustJSON(t, result))
	}
}

func TestFlowDetailsKeepGoodMessagesAroundMalformedProtobuf(t *testing.T) {
	body, err := netplane.EncodeGRPC([]netplane.GRPCMessage{
		{Body: []byte{0x0a, 3, 'o', 'n', 'e'}},
		{Body: []byte{0x0a, 10, 'x'}},
		{Body: []byte{0x0a, 3, 't', 'w', 'o'}},
	}, "identity")
	if err != nil {
		t.Fatal(err)
	}
	input := testFlow("https://offline.invalid/bilibili.broadcast.v1.Broadcast/Subscribe", body)
	input.Flow.Grpc, input.Flow.GrpcStatus = true, "8"
	result := details(t, input)
	section := result.Sections[1]
	if result.Status != "partial" || section.Status != "partial" || !strings.Contains(string(section.Data), `"target_paths":["one"]`) || !strings.Contains(string(section.Data), `"target_paths":["two"]`) || !strings.Contains(string(section.Data), `"index":1`) {
		t.Fatalf("good messages hidden by failed neighbor=%s", mustJSON(t, result))
	}
}

func TestFlowDetailsOpaqueMossAnyRequiresDescriptorWithoutLosingBytes(t *testing.T) {
	any := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "example/unknown.Type")
	any = protowire.AppendBytes(protowire.AppendTag(any, 2, protowire.BytesType), []byte{0xff})
	frame := protowire.AppendBytes(protowire.AppendTag(nil, 3, protowire.BytesType), any)
	body, err := netplane.EncodeUnary(frame, "identity")
	if err != nil {
		t.Fatal(err)
	}
	input := testFlow("https://broadcast.invalid/sub?platform=web", body)
	input.Flow.Grpc, input.Flow.GrpcStatus = true, "8"
	result := details(t, input)
	section := result.Sections[1]
	if result.Status != "partial" || section.Kind != "moss" || section.Status != "partial" || section.Error.Code != "DESCRIPTOR_REQUIRED" || !strings.Contains(string(section.Data), `"body":"/w=="`) || !strings.Contains(string(section.Data), "example/unknown.Type") {
		t.Fatalf("opaque body incorrectly claimed complete=%s", mustJSON(t, result))
	}
}

func TestFlowDecoderConsumesOnlyExplicitImmutableDescriptorContext(t *testing.T) {
	compiled, err := execute(context.Background(), "schema compile", []byte(`{"sources":{"demo.proto":"syntax=\"proto3\";package demo;message Request{string value=1;}message Response{}service API{rpc Call(Request)returns(Response);}"},"roots":["demo.proto"]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	descriptor := compiled.(map[string]any)["descriptorBase64"].([]byte)
	bundle, err := bilibili.ImportDescriptor(descriptor, "fixture-ref")
	if err != nil {
		t.Fatal(err)
	}
	frame := []byte{0, 0, 0, 0, 7, 0x0a, 5, 'v', 'a', 'l', 'u', 'e'}
	input := testFlow("https://fixture.invalid/demo.API/Call", frame)
	input.Flow.Grpc = true
	input.Context = &bundle
	input.Flow.ResponseBodyRef = "response"
	input.Payloads["response"] = []byte{0, 0, 0, 0, 0}
	result := details(t, input)
	if result.Status != "decoded" || len(result.Sections) != 3 || result.Sections[0].ID != "descriptor.context" || !strings.Contains(string(result.Sections[1].Data), `"value":"value"`) {
		t.Fatal(string(mustJSON(t, result)))
	}
	input.DescriptorBase64 = descriptor
	if _, err := flowDecode(context.Background(), mustJSON(t, input), ""); err == nil || err.Error() != "BILIBILI_DESCRIPTOR_SOURCE_CONFLICT" {
		t.Fatal(err)
	}
	input.DescriptorBase64 = nil
	input.Context.Source.SHA256 = "wrong"
	if _, err := flowDecode(context.Background(), mustJSON(t, input), ""); err == nil || err.Error() != "BILIBILI_DESCRIPTOR_CONTEXT_IDENTITY_MISMATCH" {
		t.Fatal(err)
	}
}
