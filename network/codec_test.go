package network

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func testRegistry(t *testing.T) *Registry {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test.proto")
	err := os.WriteFile(p, []byte(`syntax="proto3";package example;message Request{string query=1;}message Response{string title=1;int64 count=2;bool enabled=3;optional int32 optional_value=4;}service Search{rpc Find(Request)returns(Response);}`), 0600)
	if err != nil {
		t.Fatal(err)
	}
	r, e := LoadSchema(p)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func TestDynamicPBStrictAndPresence(t *testing.T) {
	r := testRegistry(t)
	encoded, e := r.Encode("/example.Search/Find", json.RawMessage(`{"title":"你好","count":"9007199254740993","optional_value":0}`), false)
	if e != nil {
		t.Fatal(e)
	}
	decoded, e := r.Decode("/example.Search/Find", encoded, "", false)
	if e != nil {
		t.Fatal(e)
	}
	var v map[string]any
	json.Unmarshal(decoded, &v)
	if v["count"] != "9007199254740993" || v["title"] != "你好" || v["optionalValue"] != float64(0) {
		t.Fatalf("lost semantic information: %s", decoded)
	}
	if v["enabled"] != false {
		t.Fatal("implicit scalar default missing from effective JSON")
	}
	absent, _ := r.Encode("/example.Search/Find", json.RawMessage(`{}`), false)
	decodedAbsent, _ := r.Decode("/example.Search/Find", absent, "", false)
	var absentJSON map[string]any
	json.Unmarshal(decodedAbsent, &absentJSON)
	if _, ok := absentJSON["optionalValue"]; ok {
		t.Fatal("optional field presence was invented")
	}
	if _, e = r.Encode("/example.Search/Find", json.RawMessage(`{"nonexistent":1}`), false); e == nil {
		t.Fatal("unknown mock field was silently ignored")
	}
}
func TestFramesCompressionAndTruncation(t *testing.T) {
	r := testRegistry(t)
	plain, _ := r.Encode("/example.Search/Find", json.RawMessage(`{"title":"one"}`), false)
	var gz bytes.Buffer
	z := gzip.NewWriter(&gz)
	z.Write(plain[5:])
	z.Close()
	compressed := make([]byte, 5)
	compressed[0] = 1
	binary.BigEndian.PutUint32(compressed[1:], uint32(gz.Len()))
	compressed = append(compressed, gz.Bytes()...)
	decoded, e := r.Decode("/example.Search/Find", append(compressed, plain...), "gzip", false)
	if e != nil {
		t.Fatal(e)
	}
	var list []any
	if json.Unmarshal(decoded, &list) != nil || len(list) != 2 {
		t.Fatalf("lost stream messages: %s", decoded)
	}
	for _, bad := range [][]byte{plain[:4], plain[:len(plain)-1], {2, 0, 0, 0, 0}} {
		if _, e := r.Decode("/example.Search/Find", bad, "gzip", false); e == nil {
			t.Fatal("malformed frame accepted")
		}
	}
	if _, e := r.Decode("/example.Search/Find", compressed, "unsupported", false); e == nil {
		t.Fatal("unnegotiated compression accepted")
	}
}

func TestExportDescriptorRemainsUsableWithoutSource(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "probe.proto")
	dependency := filepath.Join(directory, "types.proto")
	for name, content := range map[string]string{
		source:     `syntax="proto3";package example;import "types.proto";import "google/protobuf/any.proto";message Request{Detail input=1;}message Response{google.protobuf.Any payload=1;}service Probe{rpc Get(Request)returns(Response);}`,
		dependency: `syntax="proto3";package example;message Detail{string name=1;}`,
	} {
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	registry, err := LoadSchema(source)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(directory, "frozen.pb")
	if err = registry.ExportDescriptor(destination); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if err = registry.ExportDescriptor(destination); err == nil {
		t.Fatal("existing descriptor was overwritten")
	}
	after, err := os.ReadFile(destination)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed export changed existing bytes")
	}
	for _, name := range []string{source, dependency} {
		if err = os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	frozen, err := LoadSchema(destination)
	if err != nil {
		t.Fatal(err)
	}
	if frozen.Hash != registry.Hash {
		t.Fatal("descriptor identity changed after export")
	}
	for _, request := range []bool{true, false} {
		input := json.RawMessage(`{"payload":{"@type":"type.googleapis.com/example.Detail","name":"Vilox"}}`)
		if request {
			input = json.RawMessage(`{"input":{"name":"Vilox"}}`)
		}
		encoded, err := frozen.Encode("/example.Probe/Get", input, request)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := frozen.Decode("/example.Probe/Get", encoded, "", request)
		if err != nil {
			t.Fatal(err)
		}
		var expected, actual any
		if json.Unmarshal(input, &expected) != nil || json.Unmarshal(decoded, &actual) != nil {
			t.Fatal("invalid roundtrip JSON")
		}
		if !reflect.DeepEqual(expected, actual) {
			t.Fatalf("transitive/Any roundtrip lost data: %s", decoded)
		}
	}
}
