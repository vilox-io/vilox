package bilibili_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/netplane/bilibili"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// A fixed wire example, independent of the decoder's descriptor traversal:
// event_id, sn=2^53+1, CLICK, extended_fields.epid=96852.
var appEventWire = []byte{
	0x0a, 0x0c, 's', 'a', 'm', 'p', 'l', 'e', '.', 'c', 'l', 'i', 'c', 'k',
	0x40, 0x81, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x10,
	0x48, 0x02,
	0x6a, 0x0d, 0x0a, 0x04, 'e', 'p', 'i', 'd', 0x12, 0x05, '9', '6', '8', '5', '2',
}

func infocDecoder(t *testing.T) (*bilibili.NeuronDecoder, *netplane.Schemas) {
	t.Helper()
	sources, roots := bilibili.InfocSchema()
	schemas, err := netplane.CompileProto(context.Background(), sources, roots)
	if err != nil {
		t.Fatal(err)
	}
	decoder, err := bilibili.NewNeuronDecoder(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	return decoder, schemas
}

func TestNeuronAppEventGoldenWirePreservesProtoSemantics(t *testing.T) {
	decoder, _ := infocDecoder(t)
	decoded, err := decoder.DecodeAppEvent(appEventWire)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(decoded, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"event_id": "sample.click", "sn": "9007199254740993", "event_category": "CLICK",
		"extended_fields": map[string]any{"epid": "96852"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded=%s want=%+v", decoded, want)
	}
	empty, err := decoder.DecodeAppEvent(nil)
	if err != nil || string(empty) != "{}" {
		t.Fatalf("absent fields were fabricated: %s err=%v", empty, err)
	}
}

func TestNeuronAppEventNestedFieldsUseSuppliedSchema(t *testing.T) {
	decoder, schemas := infocDecoder(t)
	input := []byte(`{"event_id":"exposure","app_info":{"platform":3,"buvid":"device"},"runtime_info":{"network":"WIFI"},"ctime":"1700000000000","app_exposure_info":{"content_infos":[{"event_id":"item.show","extended_fields":{"epid":"96852"}}]},"app_player_info":{"ep_id":"96852","status":3}}`)
	wire, err := schemas.FromJSON("infoc.AppEvent", input)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decoder.DecodeAppEvent(wire)
	if err != nil {
		t.Fatal(err)
	}
	var wantObject, gotObject any
	if err := json.Unmarshal(input, &wantObject); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got, &gotObject); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotObject, wantObject) {
		t.Fatalf("nested event=%s want=%s", got, input)
	}
}

func TestNeuronAppEventRejectsMalformedWire(t *testing.T) {
	decoder, _ := infocDecoder(t)
	for _, wire := range [][]byte{
		{0x0a, 5, 'x'},  // Truncated string.
		{0x40, 0x80},    // Truncated int64 varint.
		{0x0a, 1, 0xff}, // Invalid UTF-8 string.
	} {
		got, err := decoder.DecodeAppEvent(wire)
		if err == nil || got != nil || !strings.Contains(err.Error(), "NEURON_APP_EVENT_INVALID") {
			t.Fatalf("wire=%x decoded=%s err=%v", wire, got, err)
		}
	}
}

func TestNeuronAppEventAllowsUnknownProtocolFieldsAndEnums(t *testing.T) {
	decoder, _ := infocDecoder(t)
	wire := append(bytes.Clone(appEventWire), 0x98, 0x06, 1) // Unknown field 99.
	wire[24] = 99                                            // Unknown enum value is valid protobuf, not corruption.
	got, err := decoder.DecodeAppEvent(wire)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(got, &object); err != nil {
		t.Fatal(err)
	}
	if object["event_category"] != float64(99) || object["event_id"] != "sample.click" {
		t.Fatalf("unknown protocol values lost: %s", got)
	}
}

func TestNeuronBatchSeparatesFramingAndEventFailures(t *testing.T) {
	decoder, _ := infocDecoder(t)
	// CRC8 for a 40-byte payload is 0x45.
	frame := append([]byte("RDIO\x00\x00\x00\x28\x45"), appEventWire...)
	invalidEvent := bytes.Clone(frame)
	invalidEvent[11] = 0xff
	data := append(bytes.Clone(frame), invalidEvent...)
	data = append(data, frame[:len(frame)-1]...)
	got := decoder.DecodeRecordIO(data)
	if len(got.Events) != 1 || got.Events[0].Offset != 0 || got.Skipped != 0 || len(got.Errors) != 1 || got.Errors[0].Offset != len(frame) || len(got.Issues) != 1 {
		t.Fatalf("batch=%+v", got)
	}
	if !strings.Contains(got.Errors[0].Error, "NEURON_APP_EVENT_INVALID") ||
		got.Issues[0].Kind != bilibili.RecordIOTruncatedRecord || got.Issues[0].Offset != 2*len(frame) {
		t.Fatalf("failure attribution=%+v", got)
	}
}

func TestNeuronDecoderRequiresAppEventDescriptor(t *testing.T) {
	for _, files := range []*protoregistry.Files{nil, new(protoregistry.Files)} {
		if decoder, err := bilibili.NewNeuronDecoder(files); err == nil || decoder != nil {
			t.Fatalf("missing schema accepted: decoder=%+v err=%v", decoder, err)
		}
	}
}
