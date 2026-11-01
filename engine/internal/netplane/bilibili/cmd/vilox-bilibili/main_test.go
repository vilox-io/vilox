package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func invoke(t *testing.T, command string, input any) map[string]any {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var output, diagnostics bytes.Buffer
	if code := run(strings.Fields(command), bytes.NewReader(data), &output, &diagnostics); code != 0 {
		t.Fatalf("command=%s code=%d error=%s", command, code, &diagnostics)
	}
	var result map[string]any
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestCLIProtoFramesAndBarePayloadRequireExplicitMode(t *testing.T) {
	for _, encoding := range []string{"identity", "gzip", "deflate", "zstd"} {
		input := map[string]any{"messageType": "bilibili.metadata.fawkes.FawkesReq", "framed": true, "encoding": encoding, "message": map[string]any{"env": "uat"}}
		encoded := invoke(t, "grpc encode", input)
		input["bodyBase64"] = encoded["bodyBase64"]
		delete(input, "message")
		decoded := invoke(t, "grpc decode", input)
		messages := decoded["messages"].([]any)
		if len(messages) != 1 || messages[0].(map[string]any)["message"].(map[string]any)["env"] != "uat" {
			t.Fatalf("roundtrip=%+v", decoded)
		}
	}
	bare := invoke(t, "grpc decode", map[string]any{"bodyBase64": "EgN1YXQ=", "messageType": "bilibili.metadata.fawkes.FawkesReq", "framed": false})
	if bare["framed"] != false {
		t.Fatalf("bare mode=%+v", bare)
	}
	for _, input := range []string{
		`{"bodyBase64":"EgN1YXQ=","messageType":"bilibili.metadata.fawkes.FawkesReq"}`,
		`{"bodyBase64":"AAAAAAUS","messageType":"bilibili.metadata.fawkes.FawkesReq","framed":true}`,
	} {
		var output, diagnostic bytes.Buffer
		if code := run([]string{"grpc", "decode"}, strings.NewReader(input), &output, &diagnostic); code == 0 || output.Len() != 0 {
			t.Fatalf("bad input accepted=%s output=%s diagnostic=%s", input, &output, &diagnostic)
		}
	}
	var output, diagnostic bytes.Buffer
	if code := run([]string{"grpc", "encode"}, strings.NewReader(`{"messageType":"bilibili.metadata.fawkes.FawkesReq","framed":true,"encoding":"snappy","message":{}}`), &output, &diagnostic); code == 0 || output.Len() != 0 {
		t.Fatalf("unsupported encoding accepted: code=%d out=%s err=%s", code, &output, &diagnostic)
	}
	if !strings.Contains(diagnostic.String(), "UNSUPPORTED_ENCODING") {
		t.Fatalf("unsupported codec lacks business error code: %s", &diagnostic)
	}
}

func TestCLIMultipleFramesKeepCompressionFlags(t *testing.T) {
	input := map[string]any{"messageType": "bilibili.metadata.fawkes.FawkesReq", "framed": true, "encoding": "deflate",
		"messages": []any{map[string]any{"compressed": false, "message": map[string]any{"env": "fat1"}}, map[string]any{"compressed": true, "message": map[string]any{"env": "uat"}}}}
	encoded := invoke(t, "grpc encode", input)
	delete(input, "messages")
	input["bodyBase64"] = encoded["bodyBase64"]
	decoded := invoke(t, "grpc decode", input)
	messages := decoded["messages"].([]any)
	if len(messages) != 2 || messages[0].(map[string]any)["compressed"] != false || messages[1].(map[string]any)["compressed"] != true {
		t.Fatalf("compression flags lost=%+v", decoded)
	}
}

func TestCLIDescriptorCompileImportAndMethodResolution(t *testing.T) {
	compiled := invoke(t, "schema compile", map[string]any{"sources": map[string]string{"sample.proto": `syntax="proto3";package demo;message Request {string name=1;}message Reply {int64 id=1;}service API {rpc Call(Request)returns(Reply);}`}, "roots": []string{"sample.proto"}})
	wire, err := base64.StdEncoding.DecodeString(compiled["descriptorBase64"].(string))
	if err != nil {
		t.Fatal(err)
	}
	descriptor := filepath.Join(t.TempDir(), "sample.desc")
	if err := os.WriteFile(descriptor, wire, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := execute(context.Background(), "method resolve", []byte(`{"path":"/demo.API/Call","direction":"response"}`), descriptor)
	if err != nil || result.(map[string]any)["messageType"] != "demo.Reply" {
		t.Fatalf("method=%+v err=%v", result, err)
	}
	result, err = execute(context.Background(), "grpc decode", []byte(`{"path":"/demo.API/Call","direction":"request","framed":false,"bodyBase64":"CgN2aWxveA=="}`), descriptor)
	if err == nil {
		t.Fatal("truncated protobuf was accepted", result)
	}
	result, err = execute(context.Background(), "grpc decode", []byte(`{"path":"/demo.API/Call","direction":"request","framed":false,"bodyBase64":"CgV2aWxveA=="}`), descriptor)
	if err != nil || !strings.Contains(string(mustJSON(t, result)), "vilox") {
		t.Fatalf("import decode=%+v err=%v", result, err)
	}
}

func TestCLIRejectsUnknownFieldsMultipleObjectsAndNonObjects(t *testing.T) {
	for _, input := range []string{`{"code":-509,"extra":true}`, `{"code":-509}{"code":-503}`, `null`, `[]`} {
		var output, diagnostic bytes.Buffer
		if code := run([]string{"mock", "error"}, strings.NewReader(input), &output, &diagnostic); code != 65 || output.Len() != 0 {
			t.Fatalf("input=%s exit=%d out=%s err=%s", input, code, &output, &diagnostic)
		}
	}
	var output, diagnostic bytes.Buffer
	if code := run([]string{"--help"}, strings.NewReader(""), &output, &diagnostic); code != 0 || !strings.Contains(diagnostic.String(), "neuron") {
		t.Fatalf("help exit=%d output=%s", code, &diagnostic)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
