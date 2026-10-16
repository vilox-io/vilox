package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	network "vilox.local/network"
)

const admissionInputLimit = 16 << 20
const admissionDescriptorLimit = 128 << 20

type admissionInput struct {
	ProtocolVersion            int             `json:"protocolVersion"`
	CompiledDescriptorPath     string          `json:"compiledDescriptorPath,omitempty"`
	SchemaHash                 string          `json:"schemaHash,omitempty"`
	Scene                      json.RawMessage `json:"scene"`
	SceneInputSHA256           string          `json:"sceneInputSha256"`
	ExpectedNativeBinarySHA256 string          `json:"expectedNativeBinarySha256,omitempty"`
}
type admissionIdentity struct {
	SchemaMode            string `json:"schemaMode,omitempty"`
	SchemaHash            string `json:"schemaHash,omitempty"`
	DescriptorBytesSHA256 string `json:"descriptorBytesSha256,omitempty"`
	SceneInputSHA256      string `json:"sceneInputSha256,omitempty"`
	NativeBinarySHA256    string `json:"nativeBinarySha256,omitempty"`
	ProfileID             string `json:"profileId,omitempty"`
	ProfileIdentityHash   string `json:"profileIdentityHash,omitempty"`
}
type admissionIssue struct {
	Stage      string `json:"stage"`
	Code       string `json:"code"`
	RuleIndex  *int   `json:"ruleIndex,omitempty"`
	Correction string `json:"correction"`
}
type ruleAdmission struct {
	Index                   int    `json:"index"`
	ResponseEncoding        string `json:"responseEncoding"`
	UpstreamPatchValidation string `json:"upstreamPatchValidation"`
}
type admissionReceipt struct {
	admissionIdentity
	SceneHashNamespace         string          `json:"sceneHashNamespace"`
	ProfileHashNamespace       string          `json:"profileHashNamespace"`
	NativeBinaryHashNamespace  string          `json:"nativeBinaryHashNamespace"`
	Rules                      []ruleAdmission `json:"rules"`
	RuntimePreparationRequired bool            `json:"runtimePreparationRequired"`
	BusinessAcceptance         string          `json:"businessAcceptance"`
}
type admissionResult struct {
	ProtocolVersion int               `json:"protocolVersion"`
	Status          string            `json:"status"`
	Scope           string            `json:"scope"`
	Measured        admissionIdentity `json:"measured"`
	Issues          []admissionIssue  `json:"issues"`
	Receipt         *admissionReceipt `json:"receipt"`
}

func rejected(stage, code, correction string) admissionResult {
	return admissionResult{ProtocolVersion: 1, Status: "rejected", Scope: "offline_mock_admission", Issues: []admissionIssue{{Stage: stage, Code: code, Correction: correction}}}
}
func writeAdmission(out io.Writer, result admissionResult) int {
	if json.NewEncoder(out).Encode(result) != nil {
		return 1
	}
	if result.Status != "admitted" {
		return 1
	}
	return 0
}
func digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

var admissionSHA = regexp.MustCompile(`^[0-9a-f]{64}$`)

// readStableRegular reads one bound file and rejects size/type/identity changes.
// Paths and raw IO diagnostics are never projected to offline output.
// For os.Executable this measures the current path's file, not loaded memory.
// A parent must guard a pinned executable before/after spawning (future B2).
func readStableRegular(name string, limit int64) ([]byte, error) {
	before, err := os.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > limit {
		return nil, errors.New("file unavailable")
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) || opened.Size() != before.Size() || !opened.ModTime().Equal(before.ModTime()) {
		return nil, errors.New("file changed")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) != opened.Size() {
		return nil, errors.New("file read incomplete")
	}
	after, err := file.Stat()
	if err != nil || !os.SameFile(opened, after) || opened.Size() != after.Size() || !opened.ModTime().Equal(after.ModTime()) {
		return nil, errors.New("file changed")
	}
	pathAfter, err := os.Lstat(name)
	if err != nil || !pathAfter.Mode().IsRegular() || !os.SameFile(after, pathAfter) || after.Size() != pathAfter.Size() || !after.ModTime().Equal(pathAfter.ModTime()) {
		return nil, errors.New("path changed")
	}
	return data, nil
}

func validateScene(in io.Reader, out io.Writer, profiles []network.ProtocolProfile) (code int) {
	// A profile/codec panic must not fall through live main's raw-error logger.
	defer func() {
		if recover() != nil {
			code = writeAdmission(out, rejected("internal", "admission_failed", "Inspect the native implementation; no admission receipt was issued"))
		}
	}()
	result := rejected("input", "invalid_envelope", "Provide one canonical version 1 envelope with exact Scene bytes and a pinned graph when required")
	reject := func(stage, code, correction string) int {
		result.Status = "rejected"
		result.Receipt = nil
		result.Issues = []admissionIssue{{Stage: stage, Code: code, Correction: correction}}
		return writeAdmission(out, result)
	}
	data, err := io.ReadAll(io.LimitReader(in, admissionInputLimit+1))
	if err != nil || len(data) > admissionInputLimit {
		return reject("input", "input_limit_or_io", "Supply at most 16 MiB of complete JSON")
	}
	if err = checkAdmissionControls(data); err != nil {
		return writeAdmission(out, result)
	}
	var input admissionInput
	if err = strictAdmissionDecode(data, &input); err != nil || input.ProtocolVersion != 1 || !admissionSHA.MatchString(input.SceneInputSHA256) || (input.ExpectedNativeBinarySHA256 != "" && !admissionSHA.MatchString(input.ExpectedNativeBinarySHA256)) {
		return writeAdmission(out, result)
	}
	result.Measured.SceneInputSHA256 = digest(input.Scene)
	if result.Measured.SceneInputSHA256 != input.SceneInputSHA256 {
		return reject("scene_identity", "scene_hash_mismatch", "Hash the exact native scene JSON bytes; this is not SDK Scenario.hash")
	}
	var scene network.Scene
	if err = strictAdmissionDecode(input.Scene, &scene); err != nil || scene.ID == "" {
		return reject("scene_identity", "invalid_scene", "Provide a nonempty Scene identity and canonical native Scene fields")
	}
	var envelope map[string]json.RawMessage
	if err = json.Unmarshal(data, &envelope); err != nil {
		return writeAdmission(out, result)
	}
	_, hasDescriptor := envelope["compiledDescriptorPath"]
	_, hasSchema := envelope["schemaHash"]
	var registry *network.Registry
	if hasDescriptor || hasSchema {
		if !hasDescriptor || !hasSchema || !admissionSHA.MatchString(input.SchemaHash) || !filepath.IsAbs(input.CompiledDescriptorPath) || strings.HasSuffix(strings.ToLower(input.CompiledDescriptorPath), ".proto") || strings.HasSuffix(strings.ToLower(input.CompiledDescriptorPath), ".json") {
			return reject("descriptor", "compiled_graph_required", "Supply both an absolute regular compiled FileDescriptorSet and its exact SHA-256, or omit both for a Scene requiring no graph")
		}
		graph, readErr := readStableRegular(input.CompiledDescriptorPath, admissionDescriptorLimit)
		if readErr != nil {
			return reject("descriptor", "descriptor_unavailable", "Supply a stable nonempty regular compiled graph of at most 128 MiB")
		}
		result.Measured.DescriptorBytesSHA256 = digest(graph)
		registry, err = network.LoadCompiledDescriptor(graph)
		if err != nil {
			return reject("descriptor", "invalid_descriptor_graph", "Export a complete compiled graph including every imported descriptor")
		}
		result.Measured.SchemaMode = "compiled"
		result.Measured.SchemaHash = registry.Hash
		if result.Measured.DescriptorBytesSHA256 != input.SchemaHash || registry.Hash != input.SchemaHash {
			return reject("descriptor", "schema_hash_mismatch", "Re-admit against the exact frozen exported graph and its measured SHA-256")
		}
	} else {
		result.Measured.SchemaMode = "not_required"
	}
	executable, err := os.Executable()
	if err != nil {
		return reject("native_identity", "binary_unavailable", "Use a readable regular native executable")
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return reject("native_identity", "binary_unavailable", "Use a readable regular native executable")
	}
	binary, err := readStableRegular(executable, 512<<20)
	if err != nil {
		return reject("native_identity", "binary_unavailable", "Use a stable native executable of at most 512 MiB")
	}
	result.Measured.NativeBinarySHA256 = digest(binary)
	if input.ExpectedNativeBinarySHA256 != "" && input.ExpectedNativeBinarySHA256 != result.Measured.NativeBinarySHA256 {
		return reject("native_identity", "binary_hash_mismatch", "Re-admit with the current measured executable identity")
	}
	prepared, profile, err := network.PrepareScene(scene, registry, network.RegisterProfiles(profiles...))
	if err != nil {
		stage := "scene"
		var issue *network.AdmissionError
		if errors.As(err, &issue) {
			stage = issue.Stage
		}
		result.Issues = []admissionIssue{{Stage: stage, Code: "scene_rejected", Correction: admissionCorrection(stage)}}
		if issue != nil && issue.RuleIndex >= 0 {
			index := issue.RuleIndex
			result.Issues[0].RuleIndex = &index
		}
		return writeAdmission(out, result)
	}
	result.Measured.ProfileID = profile.ID()
	profileBytes, err := json.Marshal(struct {
		Version  int               `json:"version"`
		ID       string            `json:"id"`
		Metadata map[string]string `json:"metadataTypes"`
		Binary   string            `json:"nativeBinarySha256"`
	}{1, profile.ID(), profile.MetadataTypes(), result.Measured.NativeBinarySHA256})
	if err != nil {
		return reject("profile", "profile_identity_unavailable", "Use a profile with serializable registered metadata")
	}
	result.Measured.ProfileIdentityHash = digest(profileBytes)
	rules := make([]ruleAdmission, 0, len(prepared.Rules))
	for i, r := range prepared.Rules {
		encoding, upstream := "native_encoded", "not_applicable"
		if r.Mode == "pb_patch" {
			encoding = "not_applicable"
		}
		if r.Mode == "pb_patch" || r.Mode == "json_patch" || r.Mode == "overlay" || r.Mode != "" && r.Mode != "replace" {
			upstream = "required"
		}
		rules = append(rules, ruleAdmission{i, encoding, upstream})
	}
	result.Status = "admitted"
	result.Issues = []admissionIssue{}
	result.Receipt = &admissionReceipt{admissionIdentity: result.Measured, SceneHashNamespace: "vilox.native.scene-input.sha256.v1", ProfileHashNamespace: "vilox.native.profile.sha256.v1", NativeBinaryHashNamespace: "vilox.native.executable-file.sha256.v1", Rules: rules, RuntimePreparationRequired: true, BusinessAcceptance: "not_evaluated"}
	return writeAdmission(out, result)
}
func admissionCorrection(stage string) string {
	switch stage {
	case "profile":
		return "Select a profile actually registered in this native build"
	case "rule_identity":
		return "Give every rule a distinct nonempty identity"
	case "body_json", "patch_json":
		return "Provide valid exact JSON values and exact-number markers"
	case "profile_rule", "mode":
		return "Use supported modes and their profile constraints without changing upstream properties"
	case "schema_identity":
		return "Bind each protobuf rule to the exact frozen descriptor hash"
	case "endpoint":
		return "Provide an exact host, slash-prefixed path and method"
	case "query_identity":
		return "Use bounded query matchers without line breaks"
	case "response_parameters":
		return "Use valid HTTP/gRPC status and delay bounds"
	case "response_encoding":
		return "Use a unary method and response fields/scalars accepted by its native descriptor; aliases follow protojson"
	case "request_identity":
		return "Use non-root JSON Pointers to canonical scalar request fields with native-supported values"
	case "rule_conflict":
		return "Make active rules disjoint at the same endpoint"
	default:
		return "Correct the native Scene preparation constraint"
	}
}
func strictAdmissionDecode(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}

// Control keys are canonical and unique. Body/patch/request scalar JSON remains
// opaque, preserving the existing exact-JSON and native value contracts.
func checkAdmissionControls(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := readAdmissionControl(decoder, "envelope"); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}
func readAdmissionControl(d *json.Decoder, kind string) error {
	if kind == "opaque" {
		var raw json.RawMessage
		return d.Decode(&raw)
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token == nil && (kind == "map" || kind == "rules" || kind == "patches" || kind == "selector") {
		return nil
	}
	if kind == "rules" || kind == "patches" {
		if token != json.Delim('[') {
			return errors.New("expected array")
		}
		child := "rule"
		if kind == "patches" {
			child = "patch"
		}
		for d.More() {
			if err := readAdmissionControl(d, child); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	}
	if token != json.Delim('{') {
		return errors.New("expected object")
	}
	fields := map[string]string{}
	switch kind {
	case "envelope":
		fields = map[string]string{"protocolVersion": "opaque", "compiledDescriptorPath": "opaque", "schemaHash": "opaque", "scene": "scene", "sceneInputSha256": "opaque", "expectedNativeBinarySha256": "opaque"}
	case "scene":
		fields = map[string]string{"id": "opaque", "profileId": "opaque", "rules": "rules", "strictHosts": "opaque"}
	case "rule":
		fields = map[string]string{"schemaHash": "opaque", "patches": "patches", "mode": "opaque", "id": "opaque", "host": "opaque", "path": "opaque", "method": "opaque", "protocol": "opaque", "body": "opaque", "requestFields": "map", "queryFields": "map", "marker": "opaque", "status": "opaque", "grpcStatus": "opaque", "headers": "map", "trailers": "map", "delayMs": "opaque", "required": "opaque", "enabled": "opaque"}
	case "patch":
		fields = map[string]string{"op": "opaque", "path": "opaque", "value": "opaque", "selector": "selector"}
	case "selector":
		fields = map[string]string{"collection": "opaque", "field": "opaque", "equals": "opaque"}
	}
	seen := map[string]bool{}
	for d.More() {
		keyToken, err := d.Token()
		if err != nil {
			return err
		}
		key, ok := keyToken.(string)
		if !ok || seen[key] {
			return errors.New("duplicate control key")
		}
		seen[key] = true
		next, ok := fields[key]
		if kind == "map" {
			next, ok = "opaque", true
		}
		if !ok {
			return errors.New("unknown control key")
		}
		if err := readAdmissionControl(d, next); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}
