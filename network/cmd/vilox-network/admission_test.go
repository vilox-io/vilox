package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	network "vilox.local/network"
)

func admissionFixture(t *testing.T) (admissionInput, network.Scene) {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join(root, "schema.proto")
	text := `syntax="proto3";package example;message Request{string query=1;}message Response{string title=1;bool enabled=2;}service Search{rpc Find(Request)returns(Response);}`
	if err := os.WriteFile(source, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	registry, err := network.LoadSchema(source)
	if err != nil {
		t.Fatal(err)
	}
	graph := filepath.Join(root, "frozen.pb")
	if err = registry.ExportDescriptor(graph); err != nil {
		t.Fatal(err)
	}
	scene := network.Scene{ID: "scene", ProfileID: "core", Rules: []network.Rule{{ID: "r", Host: "fixture.invalid", Path: "/example.Search/Find", Method: "POST", Protocol: "grpc", SchemaHash: registry.Hash, Body: json.RawMessage(`{"title":"private_sentinel_7a"}`), RequestFields: map[string]json.RawMessage{"/query": json.RawMessage(`"private_sentinel_7a"`)}}}}
	raw, err := json.Marshal(scene)
	if err != nil {
		t.Fatal(err)
	}
	return admissionInput{ProtocolVersion: 1, CompiledDescriptorPath: graph, SchemaHash: registry.Hash, Scene: raw, SceneInputSHA256: digest(raw)}, scene
}
func marshalAdmission(t *testing.T, input admissionInput, scene network.Scene) []byte {
	t.Helper()
	raw, err := json.Marshal(scene)
	if err != nil {
		t.Fatal(err)
	}
	input.Scene = raw
	input.SceneInputSHA256 = digest(raw)
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func checkOfflineOutput(t *testing.T, data []byte, code int, status string) admissionResult {
	t.Helper()
	if bytes.Contains(data, []byte("private_sentinel_7a")) {
		t.Fatalf("private data leaked: %s", data)
	}
	var result admissionResult
	if err := strictAdmissionDecode(data, &result); err != nil {
		t.Fatalf("invalid result: %s %v", data, err)
	}
	if result.Status != status || result.Scope != "offline_mock_admission" || result.ProtocolVersion != 1 || (code == 0) != (status == "admitted") {
		t.Fatalf("invalid status: %s exit=%d", data, code)
	}
	if status == "rejected" && (result.Receipt != nil || len(result.Issues) != 1) {
		t.Fatalf("invalid failed receipt: %s", data)
	}
	return result
}
func TestOfflineAdmissionIdentityPrivacyAndConstraints(t *testing.T) {
	input, scene := admissionFixture(t)
	cases := []struct {
		name          string
		change        func(*admissionInput, *network.Scene)
		status, stage string
	}{
		{"valid", func(*admissionInput, *network.Scene) {}, "admitted", ""},
		{"no_profile", func(_ *admissionInput, s *network.Scene) { s.ProfileID = "" }, "rejected", "profile"},
		{"unknown_profile", func(_ *admissionInput, s *network.Scene) { s.ProfileID = "private_sentinel_7a" }, "rejected", "profile"},
		{"missing_scene_id", func(_ *admissionInput, s *network.Scene) { s.ID = "" }, "rejected", "scene_identity"},
		{"private_proto_error", func(_ *admissionInput, s *network.Scene) {
			s.Rules[0].Body = json.RawMessage(`{"enabled":"private_sentinel_7a"}`)
		}, "rejected", "response_encoding"},
		{"private_request_error", func(_ *admissionInput, s *network.Scene) {
			s.Rules[0].RequestFields = map[string]json.RawMessage{"/private_sentinel_7a": json.RawMessage(`"private_sentinel_7a"`)}
		}, "rejected", "request_identity"},
		{"unknown_body", func(_ *admissionInput, s *network.Scene) {
			s.Rules[0].Body = json.RawMessage(`{"private_sentinel_7a":"value"}`)
		}, "rejected", "response_encoding"},
		{"pb_patch_scope", func(_ *admissionInput, s *network.Scene) {
			s.Rules[0].Mode = "pb_patch"
			s.Rules[0].Body = nil
			s.Rules[0].Patches = []network.PBPatch{{Op: "replace", Path: "/upstreamOnly", Value: json.RawMessage(`"private_sentinel_7a"`)}}
		}, "admitted", ""},
		{"private_patch_error", func(_ *admissionInput, s *network.Scene) {
			s.Rules[0].Mode = "pb_patch"
			s.Rules[0].Body = nil
			s.Rules[0].Patches = []network.PBPatch{{Op: "private_sentinel_7a", Path: "/title", Value: json.RawMessage(`"private_sentinel_7a"`)}}
		}, "rejected", "mode"},
		{"binary_pin", func(i *admissionInput, _ *network.Scene) { i.ExpectedNativeBinarySHA256 = strings.Repeat("0", 64) }, "rejected", "native_identity"},
		{"graph_pin", func(i *admissionInput, _ *network.Scene) { i.SchemaHash = strings.Repeat("0", 64) }, "rejected", "descriptor"},
		{"missing_graph", func(i *admissionInput, _ *network.Scene) {
			i.CompiledDescriptorPath = filepath.Join(t.TempDir(), "absent.pb")
		}, "rejected", "descriptor"},
		{"relative_graph", func(i *admissionInput, _ *network.Scene) { i.CompiledDescriptorPath = "frozen.pb" }, "rejected", "descriptor"},
		{"source_graph", func(i *admissionInput, _ *network.Scene) {
			i.CompiledDescriptorPath = filepath.Join(t.TempDir(), "source.proto")
		}, "rejected", "descriptor"},
		{"empty_rules_still_pin", func(i *admissionInput, s *network.Scene) { s.Rules = nil; i.SchemaHash = strings.Repeat("0", 64) }, "rejected", "descriptor"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i := input
			var s network.Scene
			raw, _ := json.Marshal(scene)
			json.Unmarshal(raw, &s)
			tc.change(&i, &s)
			data := marshalAdmission(t, i, s)
			before := append([]byte(nil), data...)
			var output bytes.Buffer
			code := validateScene(bytes.NewReader(data), &output, protocolProfiles())
			result := checkOfflineOutput(t, output.Bytes(), code, tc.status)
			if !bytes.Equal(before, data) {
				t.Fatal("input changed")
			}
			if tc.stage != "" && result.Issues[0].Stage != tc.stage {
				t.Fatalf("wrong stage: %+v", result.Issues)
			}
			if tc.status == "admitted" {
				if result.Receipt.SceneHashNamespace == "" || !result.Receipt.RuntimePreparationRequired || result.Receipt.BusinessAcceptance != "not_evaluated" || result.Measured.SchemaHash != input.SchemaHash || result.Measured.ProfileID != "core" {
					t.Fatalf("invalid admitted identity: %+v", result)
				}
				if tc.name == "pb_patch_scope" && (result.Receipt.Rules[0].ResponseEncoding != "not_applicable" || result.Receipt.Rules[0].UpstreamPatchValidation != "required") {
					t.Fatal("patch application overstated")
				}
			}
		})
	}
	data := marshalAdmission(t, input, scene)
	var envelope map[string]json.RawMessage
	json.Unmarshal(data, &envelope)
	envelope["sceneInputSha256"] = json.RawMessage(`"` + strings.Repeat("0", 64) + `"`)
	bad, _ := json.Marshal(envelope)
	var output bytes.Buffer
	code := validateScene(bytes.NewReader(bad), &output, nil)
	result := checkOfflineOutput(t, output.Bytes(), code, "rejected")
	if result.Issues[0].Stage != "scene_identity" {
		t.Fatal("unverified Scene hash accepted")
	}
}
func TestOfflineAdmissionStrictControlsAndLimits(t *testing.T) {
	input, scene := admissionFixture(t)
	valid := marshalAdmission(t, input, scene)
	cases := map[string][]byte{
		"unknown_envelope":   append([]byte(`{"private_sentinel_7a":true,`), valid[1:]...),
		"duplicate_envelope": append([]byte(`{"protocolVersion":1,`), valid[1:]...),
		"alias_envelope":     bytes.Replace(valid, []byte(`"protocolVersion"`), []byte(`"ProtocolVersion"`), 1),
		"duplicate_scene":    bytes.Replace(valid, []byte(`"scene":{`), []byte(`"scene":{"id":"other",`), 1),
		"unknown_rule":       bytes.Replace(valid, []byte(`"rules":[{`), []byte(`"rules":[{"private_sentinel_7a":true,`), 1),
		"duplicate_matcher":  bytes.Replace(valid, []byte(`"requestFields":{`), []byte(`"requestFields":{"/query":"other",`), 1),
		"trailing":           append(append([]byte(nil), valid...), []byte(` {}`)...),
		"malformed":          []byte(`{"scene":"private_sentinel_7a"`),
		"oversized":          bytes.Repeat([]byte(" "), admissionInputLimit+1),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			code := validateScene(bytes.NewReader(data), &out, nil)
			checkOfflineOutput(t, out.Bytes(), code, "rejected")
		})
	}
	// Ordinary body duplicates stay opaque. JSON/PB codecs decide their meaning.
	scene.Rules[0].Protocol = "json"
	scene.Rules[0].SchemaHash = ""
	scene.Rules[0].RequestFields = nil
	scene.Rules[0].Body = json.RawMessage(`{"x":1,"x":2}`)
	data := marshalAdmission(t, input, scene)
	var out bytes.Buffer
	code := validateScene(bytes.NewReader(data), &out, nil)
	checkOfflineOutput(t, out.Bytes(), code, "admitted")
	empty := filepath.Join(t.TempDir(), "empty.pb")
	os.WriteFile(empty, nil, 0600)
	huge := filepath.Join(t.TempDir(), "huge.pb")
	file, err := os.Create(huge)
	if err != nil {
		t.Fatal(err)
	}
	file.Truncate(admissionDescriptorLimit + 1)
	file.Close()
	symlink := filepath.Join(t.TempDir(), "link.pb")
	if err = os.Symlink(input.CompiledDescriptorPath, symlink); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{empty, huge, symlink} {
		i := input
		i.CompiledDescriptorPath = name
		data = marshalAdmission(t, i, scene)
		out.Reset()
		code = validateScene(bytes.NewReader(data), &out, nil)
		checkOfflineOutput(t, out.Bytes(), code, "rejected")
	}
}

type failedAdmissionWriter struct{}

func (failedAdmissionWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func TestOfflineAdmissionOutputFailure(t *testing.T) {
	input, scene := admissionFixture(t)
	data := marshalAdmission(t, input, scene)
	if validateScene(bytes.NewReader(data), failedAdmissionWriter{}, nil) == 0 {
		t.Fatal("output failure admitted")
	}
}

func TestOfflineAdmissionRealCLIHasNoWorkerOrImportSideEffects(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "vilox-network")
	args := []string{"build", "-o", executable}
	if len(protocolProfiles()) > 0 {
		args = append(args, "-tags=vilox_bilibili")
	}
	args = append(args, ".")
	build := exec.Command("go", args...)
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("native child build: %v\n%s", err, data)
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	binaryHash := digest(binary)
	input, scene := admissionFixture(t)
	input.ExpectedNativeBinarySHA256 = binaryHash
	legalToken, exactArgs := false, false
	run := func(t *testing.T, data []byte, extra []string, status string) admissionResult {
		t.Helper()
		cwd := t.TempDir()
		life := filepath.Join(cwd, "worker.json")
		evidence := filepath.Join(cwd, "evidence.db")
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		arguments := append([]string{"--validate-scene"}, extra...)
		if exactArgs {
			arguments = extra
		}
		cmd := exec.CommandContext(ctx, executable, arguments...)
		cmd.Dir = cwd
		for _, entry := range os.Environ() {
			if !strings.HasPrefix(entry, "VILOX_") {
				cmd.Env = append(cmd.Env, entry)
			}
		}
		cmd.Env = append(cmd.Env, "VILOX_NETWORK_PARENT_PIPE=1", "VILOX_NETWORK_LIFECYCLE="+life, "VILOX_NETWORK_WORKER_ID=network_"+strings.Repeat("a", 32), "VILOX_NETWORK_OWNER_PID=1234")
		if legalToken {
			cmd.Env = append(cmd.Env, "VILOX_NETWORK_TOKEN="+strings.Repeat("valid-private-token-", 4))
		}
		cmd.Stdin = bytes.NewReader(data)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("child failed: %v", err)
			}
			code = exit.ExitCode()
		}
		if ctx.Err() != nil {
			t.Fatal("offline child did not exit")
		}
		if stderr.Len() != 0 {
			t.Fatalf("raw offline stderr: %s", stderr.Bytes())
		}
		result := checkOfflineOutput(t, stdout.Bytes(), code, status)
		entries, err := os.ReadDir(cwd)
		if err != nil || len(entries) != 0 {
			t.Fatalf("offline side effects: %v %v evidence=%s", entries, err, evidence)
		}
		if status == "admitted" && (result.Measured.NativeBinarySHA256 != binaryHash || result.Receipt.NativeBinaryHashNamespace != "vilox.native.executable-file.sha256.v1") {
			t.Fatal("binary identity not measured")
		}
		return result
	}
	data := marshalAdmission(t, input, scene)
	run(t, data, nil, "admitted")
	// JSON-only Scenes preserve live PrepareScene(nil registry) behavior. The
	// same executable still rejects a protobuf rule without its graph.
	jsonInput := input
	jsonInput.CompiledDescriptorPath, jsonInput.SchemaHash = "", ""
	jsonScene := network.Scene{ID: "json-only", ProfileID: "core", Rules: []network.Rule{{ID: "json", Host: "fixture.invalid", Path: "/fixture", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"value":"private_sentinel_7a"}`)}}}
	jsonResult := run(t, marshalAdmission(t, jsonInput, jsonScene), nil, "admitted")
	if jsonResult.Measured.SchemaMode != "not_required" || jsonResult.Measured.SchemaHash != "" || jsonResult.Measured.DescriptorBytesSHA256 != "" || jsonResult.Receipt.SchemaMode != "not_required" {
		t.Fatal("JSON admission fabricated a graph identity")
	}
	withoutGraph := scene
	withoutGraph.Rules = append([]network.Rule(nil), scene.Rules...)
	withoutGraph.Rules[0].SchemaHash = ""
	if run(t, marshalAdmission(t, jsonInput, withoutGraph), nil, "rejected").Issues[0].Stage != "response_encoding" {
		t.Fatal("gRPC without graph did not retain native preparation refusal")
	}
	// Both tagged and core builds must prove their actual registry selection.
	for _, id := range []string{"core", "bilibili", "unregistered"} {
		t.Run(id, func(t *testing.T) {
			s := scene
			s.ProfileID = id
			status := "rejected"
			if network.RegisterProfiles(protocolProfiles()...)[id] != nil {
				status = "admitted"
			}
			run(t, marshalAdmission(t, input, s), nil, status)
		})
	}
	cwd := t.TempDir()
	db := filepath.Join(cwd, "must-not-exist.db")
	for _, extra := range [][]string{{"--import-evidence", filepath.Join(cwd, "private_sentinel_7a"), "--evidence", db}, {"--describe-schema", input.CompiledDescriptorPath}, {"--data", cwd}, {"extra"}} {
		r := run(t, data, extra, "rejected")
		if r.Issues[0].Code != "mode_conflict" {
			t.Fatal("offline mode conflict not rejected")
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("conflicting offline import touched evidence")
	}
	for _, extra := range [][]string{{"--private_sentinel_7a"}, {"--validate-scene=private_sentinel_7a"}} {
		r := run(t, data, extra, "rejected")
		if r.Issues[0].Code != "invalid_flags" {
			t.Fatal("raw flag error boundary")
		}
	}
	legalToken, exactArgs = true, true
	for _, extra := range [][]string{
		{"--validate-scene=false"},
		{"--validate-scene=false", "--data", cwd},
		{"--validate-scene=false", "--import-evidence", filepath.Join(cwd, "private_sentinel_7a"), "--evidence", db},
		{"--", "--validate-scene"},
		{"--data", "--validate-scene"},
		{"--validate-scene", "--validate-scene=false"},
	} {
		// Use exact args, with a valid token and lifecycle environment. False,
		// positional or parameter-value appearances cannot enter live/import mode.
		r := run(t, data, extra, "rejected")
		if r.Issues[0].Code != "mode_conflict" {
			t.Fatal("offline false did not fail closed")
		}
	}
	entries, err := os.ReadDir(cwd)
	if err != nil || len(entries) != 0 {
		t.Fatalf("false offline mode touched data/import state: %v %v", entries, err)
	}
	legalToken, exactArgs = false, false
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	run(t, data, nil, "admitted")
	run(t, data, []string{"--proxy", listener.Addr().String()}, "rejected")
	// Same Scene ID changed body cannot use the prior scene-input pin.
	var obj map[string]json.RawMessage
	json.Unmarshal(data, &obj)
	changed := scene
	changed.Rules = append([]network.Rule(nil), scene.Rules...)
	changed.Rules[0].Body = json.RawMessage(`{"title":"different"}`)
	changedRaw, _ := json.Marshal(changed)
	obj["scene"] = changedRaw
	changedData, _ := json.Marshal(obj)
	result := run(t, changedData, nil, "rejected")
	if !reflect.DeepEqual(result.Issues[0].Stage, "scene_identity") {
		t.Fatal("changed body reused admission identity")
	}
}

func TestOfflineAdmissionDescriptorPairAndJSONCompatibility(t *testing.T) {
	compiled, _ := admissionFixture(t)
	scene := network.Scene{ID: "json-scene", ProfileID: "core", Rules: []network.Rule{{ID: "json", Host: "fixture.invalid", Path: "/json", Method: "GET", Protocol: "json", Body: json.RawMessage(`{"value":"private_sentinel_7a"}`)}}}
	cases := []struct {
		name   string
		input  admissionInput
		status string
		mode   string
	}{
		{"without_graph", admissionInput{ProtocolVersion: 1}, "admitted", "not_required"},
		{"with_graph", compiled, "admitted", "compiled"},
		{"path_only", admissionInput{ProtocolVersion: 1, CompiledDescriptorPath: compiled.CompiledDescriptorPath}, "rejected", ""},
		{"hash_only", admissionInput{ProtocolVersion: 1, SchemaHash: compiled.SchemaHash}, "rejected", ""},
		{"wrong_hash", admissionInput{ProtocolVersion: 1, CompiledDescriptorPath: compiled.CompiledDescriptorPath, SchemaHash: strings.Repeat("0", 64)}, "rejected", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			code := validateScene(bytes.NewReader(marshalAdmission(t, tc.input, scene)), &output, nil)
			result := checkOfflineOutput(t, output.Bytes(), code, tc.status)
			if tc.status == "admitted" && (result.Measured.SchemaMode != tc.mode || result.Receipt.SchemaMode != tc.mode) {
				t.Fatal("wrong graph mode")
			}
			if tc.status == "rejected" && result.Issues[0].Stage != "descriptor" {
				t.Fatal("descriptor pair was not refused")
			}
		})
	}
	data := marshalAdmission(t, admissionInput{ProtocolVersion: 1}, scene)
	for _, field := range []string{`"compiledDescriptorPath":"",`, `"schemaHash":"",`, `"compiledDescriptorPath":"","schemaHash":"",`} {
		var output bytes.Buffer
		code := validateScene(bytes.NewReader(append([]byte("{"+field), data[1:]...)), &output, nil)
		if checkOfflineOutput(t, output.Bytes(), code, "rejected").Issues[0].Stage != "descriptor" {
			t.Fatal("explicit empty graph metadata was not refused")
		}
	}
}
