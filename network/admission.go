package network

import (
	"encoding/json"
	"fmt"
	"strings"
)

// AdmissionError retains the live diagnostic and cause. Offline clients project
// only Stage and RuleIndex: the original error may contain private body values.
type AdmissionError struct {
	Stage     string
	RuleIndex int
	Cause     error
}

func (e *AdmissionError) Error() string { return e.Cause.Error() }
func (e *AdmissionError) Unwrap() error { return e.Cause }

// PrepareScene is the shared, resource-free validator used by live activation
// and offline admission. It preserves the live fail-fast order and private copy.
func PrepareScene(scene Scene, registry *Registry, profiles map[string]ProtocolProfile) (Scene, ProtocolProfile, error) {
	stage, index := "profile", -1
	fail := func(cause error) (Scene, ProtocolProfile, error) {
		return Scene{}, nil, &AdmissionError{Stage: stage, RuleIndex: index, Cause: cause}
	}
	profile, ok := profiles[scene.ProfileID]
	if !ok || scene.ProfileID == "" {
		return fail(fmt.Errorf("unknown or missing protocol profile %q", scene.ProfileID))
	}
	// Validate a private copy; failed activation must not mutate the active scene.
	scene.Rules = append([]Rule(nil), scene.Rules...)
	seen := map[string]bool{}
	for i := range scene.Rules {
		index, stage = i, "rule_identity"
		r := &scene.Rules[i]
		r.Patches = append([]PBPatch(nil), r.Patches...)
		if r.ID == "" || seen[r.ID] {
			return fail(fmt.Errorf("missing or duplicate rule id"))
		}
		seen[r.ID] = true
		stage = "body_json"
		if len(r.Body) > 0 {
			body, err := exactJSONBytes(r.Body)
			if err != nil {
				return fail(fmt.Errorf("%s body: %w", r.ID, err))
			}
			r.Body = body
		}
		stage = "patch_json"
		for j := range r.Patches {
			if len(r.Patches[j].Value) == 0 {
				continue
			}
			value, err := exactJSONBytes(r.Patches[j].Value)
			if err != nil {
				return fail(fmt.Errorf("%s patch: %w", r.ID, err))
			}
			r.Patches[j].Value = value
		}
		stage = "profile_rule"
		profileMode, err := profile.ValidateRule(*r, registry)
		if err != nil {
			return fail(fmt.Errorf("%s profile rule: %w", r.ID, err))
		}
		stage = "mode"
		if !standardMode(r.Mode) && !profileMode {
			return fail(fmt.Errorf("unsupported mock mode"))
		}
		if !profileMode && r.Marker != "" {
			return fail(fmt.Errorf("test marker is only valid for event acknowledgement"))
		}
		if r.Mode == "overlay" && (r.Protocol != "json" || len(r.Headers) > 0 || len(r.Trailers) > 0 || r.DelayMS != 0 || r.GRPCStatus != 0 || (r.Status != 0 && r.Status != 200)) {
			return fail(fmt.Errorf("overlay supports JSON body only, preserving upstream response properties"))
		}
		if r.Mode == "pb_patch" {
			if r.Protocol != "grpc" || len(r.RequestFields) == 0 || r.SchemaHash == "" || registry == nil || r.SchemaHash != registry.Hash {
				return fail(fmt.Errorf("PB patch requires matching schema and unary request identity"))
			}
			if len(r.Headers) > 0 || len(r.Trailers) > 0 || r.DelayMS != 0 || r.GRPCStatus != 0 || (r.Status != 0 && r.Status != 200) {
				return fail(fmt.Errorf("PB patch preserves upstream response properties"))
			}
			if err := validatePatches(r.Patches, profile); err != nil {
				return fail(err)
			}
		} else if r.Mode == "json_patch" {
			if r.Protocol != "json" || len(r.RequestFields) > 0 || r.SchemaHash != "" || len(r.Headers) > 0 || len(r.Trailers) > 0 || r.DelayMS != 0 || r.GRPCStatus != 0 || (r.Status != 0 && r.Status != 200) {
				return fail(fmt.Errorf("JSON patch requires JSON and preserves upstream response properties"))
			}
			if err := validatePatches(r.Patches, profile); err != nil {
				return fail(err)
			}
		} else if len(r.Patches) > 0 || r.Marker != "" {
			if !profileMode {
				return fail(fmt.Errorf("PB patch metadata requires pb_patch mode"))
			}
		}
		stage = "schema_identity"
		if r.SchemaHash != "" && (r.Protocol != "grpc" || registry == nil || r.SchemaHash != registry.Hash) {
			return fail(fmt.Errorf("rule schema hash does not match the active protobuf descriptor"))
		}
		stage = "endpoint"
		if r.Host == "" || !strings.HasPrefix(r.Path, "/") || r.Method == "" {
			return fail(fmt.Errorf("rule requires exact host, path and method"))
		}
		stage = "query_identity"
		for key, value := range r.QueryFields {
			if key == "" || len(key) > 128 || len(value) > 512 || strings.ContainsAny(key+value, "\r\n") {
				return fail(fmt.Errorf("invalid query-field matcher"))
			}
		}
		stage = "response_parameters"
		if r.Status == 0 {
			r.Status = 200
		}
		if r.Status < 100 || r.Status > 599 || r.DelayMS < 0 || r.DelayMS > 120000 || r.GRPCStatus < 0 || r.GRPCStatus > 16 {
			return fail(fmt.Errorf("invalid response parameters"))
		}
		stage = "response_encoding"
		if r.Protocol == "grpc" {
			if registry == nil {
				return fail(fmt.Errorf("gRPC rule needs schema"))
			}
			streaming, err := registry.Streaming(r.Path)
			if err != nil {
				return fail(err)
			}
			if streaming {
				return fail(fmt.Errorf("streaming RPC mocks require an explicit message sequence; single-response mock refused"))
			}
			var b []byte
			var e error
			if r.Mode != "pb_patch" {
				b, e = registry.Encode(r.Path, r.Body, false)
			}
			if e != nil {
				return fail(fmt.Errorf("%s: %w", r.ID, e))
			}
			r.encoded = b
		} else if r.Protocol == "json" {
			if !json.Valid(r.Body) {
				return fail(fmt.Errorf("invalid JSON rule"))
			}
			r.encoded = append([]byte(nil), r.Body...)
		} else {
			return fail(fmt.Errorf("unsupported protocol"))
		}
		stage = "request_identity"
		if len(r.RequestFields) > 0 {
			if r.Protocol != "grpc" {
				return fail(fmt.Errorf("request-field matching currently requires unary gRPC"))
			}
			if err := validateRequestFields(r.RequestFields); err != nil {
				return fail(err)
			}
			if err := registry.validateRequestPaths(r.Path, r.RequestFields); err != nil {
				return fail(err)
			}
		}
		stage = "rule_conflict"
		for j := 0; j < i; j++ {
			prev := scene.Rules[j]
			if (prev.Enabled == nil || *prev.Enabled) && (r.Enabled == nil || *r.Enabled) && prev.Host == r.Host && prev.Path == r.Path && prev.Method == r.Method && !disjointRequestFields(prev.RequestFields, r.RequestFields) && !disjointQueryFields(prev.QueryFields, r.QueryFields) {
				return fail(fmt.Errorf("ambiguous matching rules: %s, %s", prev.ID, r.ID))
			}
		}
	}
	return scene, profile, nil
}
