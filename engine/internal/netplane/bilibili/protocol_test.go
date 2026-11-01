package bilibili_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/netplane/bilibili"
	"google.golang.org/protobuf/encoding/protowire"
)

func businessProtocol(t *testing.T) (*bilibili.Protocol, *netplane.Schemas) {
	t.Helper()
	sources, roots, err := bilibili.ProtocolSchemas()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := netplane.CompileProto(context.Background(), sources, roots)
	if err != nil {
		t.Fatal(err)
	}
	p, err := bilibili.NewProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	return p, schemas
}

func TestBusinessMethodAliasesAndDescriptorDirections(t *testing.T) {
	for path, want := range map[string]string{
		"/bilibili.app.viewunite.mock.v1.View/View": "bilibili.app.viewunite.v1.View.View",
		"/sub?platform=web":                         "bilibili.broadcast.v1.BroadcastTunnel.CreateTunnel",
		"/sub?platform=web&v=1":                     "bilibili.broadcast.v1.BroadcastTunnel.CreateTunnel",
		"/demo.Service/Call":                        "demo.Service.Call",
	} {
		got, err := bilibili.MethodName(path)
		if err != nil || string(got) != want {
			t.Fatalf("path=%s got=%s err=%v", path, got, err)
		}
	}
	for _, path := range []string{"/demo", "/demo.Service/Call?token=private", "/demo.Service/Call/More", "/demo.Service/Call.More"} {
		if _, err := bilibili.MethodName(path); err == nil {
			t.Fatalf("accepted malformed method path %q", path)
		}
	}
	p, _ := businessProtocol(t)
	if got, err := p.MethodMessage("/bilibili.broadcast.v1.Broadcast/Subscribe", "request"); err != nil || got != "bilibili.broadcast.v1.TargetPath" {
		t.Fatalf("request=%s err=%v", got, err)
	}
	if got, err := p.MethodMessage("/bilibili.broadcast.v1.Broadcast/Subscribe", "response"); err != nil || got != "google.protobuf.Empty" {
		t.Fatalf("response=%s err=%v", got, err)
	}
	if _, err := p.MethodMessage("/bilibili.broadcast.v1.Broadcast/Subscribe", ""); err == nil {
		t.Fatal("missing direction accepted")
	}
}

func TestBusinessHeadersGoldenWireAndAllMappings(t *testing.T) {
	p, _ := businessProtocol(t)
	// FawkesReq.env = "uat", fixed independently of the encoder.
	got, err := p.DecodeHeaders(map[string][]string{
		"X-Bili-Fawkes-Req-Bin": {"EgN1YXQ=,EgN1YXQ"},
	}, map[string][]string{"x-bili-fawkes-req-bin": {"EgN1YXQ="}})
	if err != nil || len(got["x-bili-fawkes-req-bin"]) != 3 {
		t.Fatalf("metadata=%s err=%v", got, err)
	}
	for _, event := range got["x-bili-fawkes-req-bin"] {
		if string(event) != `{"env":"uat"}` {
			t.Fatalf("golden metadata=%s", event)
		}
	}
	inputs := map[string]struct{ name, value string }{
		"x-bili-locale-bin":       {"bilibili.metadata.locale.Locale", `{"c_locale":{"language":"zh","region":"CN"},"timezone":"Asia/Shanghai"}`},
		"x-bili-metadata-bin":     {"bilibili.metadata.Metadata", `{"build":1,"mobi_app":"android"}`},
		"x-bili-fawkes-req-bin":   {"bilibili.metadata.fawkes.FawkesReq", `{"env":"uat"}`},
		"x-bili-fawkes-resp-bin":  {"bilibili.metadata.fawkes.FawkesReply", `{"config":"42"}`},
		"x-bili-restriction-bin":  {"bilibili.metadata.restriction.Restriction", `{"teenagers_mode":true}`},
		"x-bili-exps-bin":         {"bilibili.metadata.parabox.Exps", `{"exps":[{"id":"9007199254740993","bucket":2}]}`},
		"x-bili-device-bin":       {"bilibili.metadata.device.Device", `{"build":1,"fts":"9007199254740993"}`},
		"x-bili-network-bin":      {"bilibili.metadata.network.Network", `{"type":"WIFI","quality":{"speed":4}}`},
		"grpc-status-details-bin": {"bilibili.rpc.Status", `{"code":8,"message":"-509"}`},
	}
	headers := map[string][]string{}
	for key, input := range inputs {
		wire, err := p.Encode(input.name, json.RawMessage(input.value))
		if err != nil {
			t.Fatal(err)
		}
		headers[key] = []string{base64.StdEncoding.EncodeToString(wire)}
	}
	decoded, err := p.DecodeHeaders(headers, nil)
	if err != nil || len(decoded) != len(inputs) {
		t.Fatalf("headers=%s err=%v", decoded, err)
	}
	for name, input := range inputs {
		if !jsonEqual(decoded[name][0], []byte(input.value)) {
			t.Fatalf("%s got=%s want=%s", name, decoded[name][0], input.value)
		}
	}
	for _, value := range []string{"***", "Cv8=", "EgV4"} {
		if _, err := p.DecodeHeaders(map[string][]string{"x-bili-fawkes-req-bin": {value}}, nil); err == nil {
			t.Fatalf("bad metadata accepted %q", value)
		}
	}
}

func TestBusinessErrorMockPreservesCodeAndAgreesWithGRPCStatus(t *testing.T) {
	p, _ := businessProtocol(t)
	for _, item := range []struct {
		code   int32
		status string
	}{{-509, "8"}, {-503, "14"}, {-400, "2"}, {1, "2"}} {
		response, err := p.ErrorMock(item.code)
		if err != nil {
			t.Fatal(err)
		}
		if response.Status != 200 || !response.Grpc || response.GrpcTrailersOnly == nil || !*response.GrpcTrailersOnly || response.Body != "" || response.BodyBase64 != "" {
			t.Fatalf("wrong terminal shape: %+v", response)
		}
		if response.Trailers["grpc-status"][0] != item.status || response.Headers["bili-status-code"][0] != response.Trailers["grpc-message"][0] {
			t.Fatalf("mapped status: %+v", response)
		}
		rule := netplane.Rule{ID: "business-error", Host: "offline.invalid", Path: "/demo.Service/Call", Method: "POST", Action: "mock",
			Status: response.Status, Headers: response.Headers, Grpc: response.Grpc, Trailers: response.Trailers, GrpcTrailersOnly: response.GrpcTrailersOnly}
		if err := netplane.ValidateRules(context.Background(), []netplane.Rule{rule}); err != nil {
			t.Fatalf("business response rejected by generic Mock boundary: %v", err)
		}
		decoded, err := p.DecodeHeaders(response.Headers, response.Trailers)
		if err != nil {
			t.Fatal(err)
		}
		var status struct {
			Code    int32 `json:"code"`
			Details []struct {
				Type string `json:"@type"`
				Code int32  `json:"code"`
			} `json:"details"`
		}
		if err := json.Unmarshal(decoded["grpc-status-details-bin"][0], &status); err != nil {
			t.Fatal(err)
		}
		if status.Code != int32(map[string]int{"8": 8, "14": 14, "2": 2}[item.status]) || len(status.Details) != 1 || status.Details[0].Code != item.code || status.Details[0].Type != "type.googleapis.com/bilibili.rpc.Status" {
			t.Fatalf("business detail=%+v", status)
		}
	}
	if _, err := p.ErrorMock(0); err == nil {
		t.Fatal("business success accepted as error")
	}
}

func TestMossRewritePreservesEnvelopeOptionsAndUnknownFields(t *testing.T) {
	p, _ := businessProtocol(t)
	wire, err := p.Encode("bilibili.broadcast.v1.BroadcastFrame", json.RawMessage(`{"options":{"message_id":"9007199254740993","sequence":"7","is_ack":true},"target_path":"/demo/Watch","body":{"@type":"custom.example/bilibili.broadcast.v1.TargetPath","target_paths":["old"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	wire = protowire.AppendTag(wire, 99, protowire.VarintType)
	wire = protowire.AppendVarint(wire, 123)
	before, err := p.DecodeMoss(wire)
	if err != nil || before.TypeURL != "custom.example/bilibili.broadcast.v1.TargetPath" || !strings.Contains(string(before.Options), "9007199254740993") {
		t.Fatalf("frame=%+v err=%v", before, err)
	}
	rewritten, err := p.RewriteMoss(wire, json.RawMessage(`{"target_paths":["new"]}`))
	if err != nil {
		t.Fatal(err)
	}
	after, err := p.DecodeMoss(rewritten)
	if err != nil || after.TargetPath != before.TargetPath || after.TypeURL != before.TypeURL || string(after.Options) != string(before.Options) || string(after.Decoded) != `{"target_paths":["new"]}` {
		t.Fatalf("before=%+v after=%+v err=%v", before, after, err)
	}
	if !strings.Contains(string(rewritten), string([]byte{0x98, 0x06, 123})) {
		t.Fatal("unknown envelope field lost")
	}
}

func TestMossUnknownPayloadStaysOpaqueAndMalformedKnownPayloadFails(t *testing.T) {
	p, _ := businessProtocol(t)
	// body.type_url=unknown.Type, body.value=0xff, target_path=/x.
	body := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "example/unknown.Type")
	body = protowire.AppendBytes(protowire.AppendTag(body, 2, protowire.BytesType), []byte{0xff})
	wire := protowire.AppendBytes(protowire.AppendTag(nil, 3, protowire.BytesType), body)
	got, err := p.DecodeMoss(wire)
	if err != nil || got.Decoded != nil || !reflect.DeepEqual(got.Body, []byte{0xff}) {
		t.Fatalf("opaque=%+v err=%v", got, err)
	}
	if _, err := p.RewriteMoss(wire, json.RawMessage(`{}`)); err == nil {
		t.Fatal("unknown Any rewritten without schema")
	}
	known := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "example/bilibili.broadcast.v1.TargetPath")
	known = protowire.AppendBytes(protowire.AppendTag(known, 2, protowire.BytesType), []byte{0xff})
	if _, err := p.DecodeMoss(protowire.AppendBytes(protowire.AppendTag(nil, 3, protowire.BytesType), known)); err == nil {
		t.Fatal("malformed known Any ignored")
	}
}

func TestMossRejectsIncompatibleImportedEnvelopeWithoutPanicking(t *testing.T) {
	schemas, err := netplane.CompileProto(context.Background(), map[string]string{"bad.proto": `syntax="proto3";package bilibili.broadcast.v1;message BroadcastFrame {int32 target_path=2;}`}, []string{"bad.proto"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := bilibili.NewProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DecodeMoss([]byte{0x10, 1}); err == nil || !strings.Contains(err.Error(), "SCHEMA_INCOMPATIBLE") {
		t.Fatalf("incompatible envelope error=%v", err)
	}
}

func jsonEqual(a, b []byte) bool {
	var left, right any
	return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && reflect.DeepEqual(left, right)
}
