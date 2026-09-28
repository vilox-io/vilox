package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	network "mtest.local/network"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodecIndependentOfProxyAndPreservesNumbers(t *testing.T) {
	req := request{Version: 1, ID: "patch", Operation: "json.patch", Body: base64.StdEncoding.EncodeToString([]byte(`{"id":9007199254740993,"name":"old"}`)), Patches: []network.PBPatch{{Op: "replace", Path: "/name", Value: json.RawMessage(`"new"`)}}}
	before := req.Body
	out, err := execute(req, nil)
	if err != nil || !out.OK || !bytes.Contains(out.Body, []byte("9007199254740993")) || req.Body != before {
		t.Fatalf("patch failed: %v %s", err, out.Body)
	}
	var responses bytes.Buffer
	err = serve(strings.NewReader(`{"version":1,"id":"a","operation":"health","unexpected":true}`+"\n"+`{"version":1,"id":"b","operation":"health"}`+"\n"), &responses, nil)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(responses.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"ok":false`) || !strings.Contains(lines[1], `"ok":true`) {
		t.Fatal(responses.String())
	}
}
func TestPinnedSchemaEncodeDecode(t *testing.T) {
	file := filepath.Join(t.TempDir(), "case.proto")
	if err := os.WriteFile(file, []byte(`syntax="proto3";package fixture;message Msg{int64 id=1;optional string label=2;}service API{rpc Get(Msg)returns(Msg);}`), 0600); err != nil {
		t.Fatal(err)
	}
	registry, err := network.LoadSchema(file)
	if err != nil {
		t.Fatal(err)
	}
	r := request{Version: 1, ID: "encode", Operation: "encode", Method: "/fixture.API/Get", SchemaHash: registry.Hash, JSON: json.RawMessage(`{"id":"9007199254740993","label":""}`)}
	encoded, err := execute(r, registry)
	if err != nil {
		t.Fatal(err)
	}
	r.Operation = "decode"
	r.Body = base64.StdEncoding.EncodeToString(encoded.Body)
	r.JSON = nil
	decoded, err := execute(r, registry)
	if err != nil || !bytes.Contains(decoded.JSON, []byte("9007199254740993")) || !bytes.Contains(decoded.JSON, []byte(`"label"`)) {
		t.Fatalf("decode: %v %s", err, decoded.JSON)
	}
	r.SchemaHash = "wrong"
	if _, err = execute(r, registry); err == nil {
		t.Fatal("mismatched schema accepted")
	}
}
