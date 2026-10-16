package network

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestAdmissionSharedPreparationAndUnchangedInput(t *testing.T) {
	registry := testRegistry(t)
	base := Scene{ID: "scene", ProfileID: "core", Rules: []Rule{{ID: "rule", Host: "fixture.invalid", Path: "/example.Search/Find", Method: "POST", Protocol: "grpc", SchemaHash: registry.Hash, Body: json.RawMessage(`{"title":"ok","optional_value":0}`), RequestFields: map[string]json.RawMessage{"/query": json.RawMessage(`"needle"`)}}}}
	cases := []struct {
		name   string
		change func(*Scene)
		stage  string
	}{
		{"valid", func(*Scene) {}, ""},
		{"json_name_alias", func(s *Scene) { s.Rules[0].Body = json.RawMessage(`{"optionalValue":0}`) }, ""},
		{"unknown_profile", func(s *Scene) { s.ProfileID = "absent" }, "profile"},
		{"missing_rule", func(s *Scene) { s.Rules[0].ID = "" }, "rule_identity"},
		{"unknown_body", func(s *Scene) { s.Rules[0].Body = json.RawMessage(`{"privateUnknown":"sentinel"}`) }, "response_encoding"},
		{"wrong_scalar", func(s *Scene) { s.Rules[0].Body = json.RawMessage(`{"enabled":"sentinel"}`) }, "response_encoding"},
		{"bad_marker", func(s *Scene) { s.Rules[0].Body = json.RawMessage(`{"count":{"__vilox_exact_json_number__":"NaN"}}`) }, "body_json"},
		{"wrong_schema", func(s *Scene) { s.Rules[0].SchemaHash = "wrong" }, "schema_identity"},
		{"missing_method", func(s *Scene) { s.Rules[0].Path = "/example.Search/Absent" }, "response_encoding"},
		{"unsafe_identity", func(s *Scene) { s.Rules[0].RequestFields["/query"] = json.RawMessage(`9007199254740993`) }, "request_identity"},
		{"root_identity", func(s *Scene) { s.Rules[0].RequestFields = map[string]json.RawMessage{"": json.RawMessage(`"x"`)} }, "request_identity"},
		{"invalid_tilde", func(s *Scene) { s.Rules[0].RequestFields = map[string]json.RawMessage{"/a~2": json.RawMessage(`"x"`)} }, "request_identity"},
		{"object_identity", func(s *Scene) { s.Rules[0].RequestFields["/query"] = json.RawMessage(`{}`) }, "request_identity"},
		{"conflict", func(s *Scene) { r := s.Rules[0]; r.ID = "other"; s.Rules = append(s.Rules, r) }, "rule_conflict"},
		{"disjoint", func(s *Scene) {
			r := s.Rules[0]
			r.ID = "other"
			r.RequestFields = map[string]json.RawMessage{"/query": json.RawMessage(`"other"`)}
			s.Rules = append(s.Rules, r)
		}, ""},
		{"disabled_invalid", func(s *Scene) {
			disabled := false
			s.Rules[0].Enabled = &disabled
			s.Rules[0].Body = json.RawMessage(`{"wrong":true}`)
		}, "response_encoding"},
		{"disabled_conflict", func(s *Scene) {
			disabled := false
			r := s.Rules[0]
			r.ID = "other"
			r.Enabled = &disabled
			s.Rules = append(s.Rules, r)
		}, ""},
		{"pb_patch_upstream_dependent", func(s *Scene) {
			s.Rules[0].Mode = "pb_patch"
			s.Rules[0].Body = nil
			s.Rules[0].Patches = []PBPatch{{Op: "replace", Path: "/fieldOnlyFutureUpstreamCanValidate", Value: json.RawMessage(`"value"`)}}
		}, ""},
		{"json_exact", func(s *Scene) {
			s.Rules[0].Protocol = "json"
			s.Rules[0].SchemaHash = ""
			s.Rules[0].RequestFields = nil
			s.Rules[0].Body = json.RawMessage(`{"duplicate":1,"duplicate":2,"count":{"__vilox_exact_json_number__":"9007199254740993"}}`)
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(base)
			var scene Scene
			if err := json.Unmarshal(raw, &scene); err != nil {
				t.Fatal(err)
			}
			tc.change(&scene)
			before, _ := json.Marshal(scene)
			service := &Service{Registry: registry, profiles: RegisterProfiles()}
			ready, profile, err := PrepareScene(scene, registry, RegisterProfiles())
			liveErr := service.PrepareScene(scene)
			if (err == nil) != (liveErr == nil) || err != nil && err.Error() != liveErr.Error() {
				t.Fatalf("offline/live drift: %v / %v", err, liveErr)
			}
			if tc.stage == "" {
				if err != nil {
					t.Fatal(err)
				}
				live := service.preparedScenes[scene.ID].scene
				readyJSON, _ := json.Marshal(ready)
				liveJSON, _ := json.Marshal(live)
				if profile.ID() != "core" || string(readyJSON) != string(liveJSON) {
					t.Fatal("different prepared result")
				}
				// proto.Marshal's field order is not a deterministic byte contract.
				for i, r := range ready.Rules {
					if r.Protocol == "grpc" && r.Mode != "pb_patch" {
						a, ae := registry.Decode(r.Path, r.encoded, "", false)
						b, be := registry.Decode(r.Path, live.Rules[i].encoded, "", false)
						var av, bv any
						json.Unmarshal(a, &av)
						json.Unmarshal(b, &bv)
						if ae != nil || be != nil || !reflect.DeepEqual(av, bv) {
							t.Fatal("different prepared encoding semantics")
						}
					}
				}
			} else {
				var failure *AdmissionError
				if !errors.As(err, &failure) || failure.Stage != tc.stage || failure.Cause == nil || failure.Error() != failure.Unwrap().Error() {
					t.Fatalf("wrong failure: %#v %v", failure, err)
				}
				if len(service.preparedScenes) != 0 {
					t.Fatal("rejection persisted prepared scene")
				}
			}
			after, _ := json.Marshal(scene)
			if string(before) != string(after) {
				t.Fatal("validation mutated input")
			}
		})
	}
}

type admissionFailureProfile struct {
	CoreProtocolProfile
	cause error
}

func (p admissionFailureProfile) ValidateRule(Rule, *Registry) (bool, error) { return false, p.cause }
func TestAdmissionCauseAndRegistration(t *testing.T) {
	cause := errors.New("private profile cause")
	p := admissionFailureProfile{cause: cause}
	profiles := RegisterProfiles(nil, p)
	scene := Scene{ProfileID: "core", Rules: []Rule{{ID: "r"}}}
	_, selected, err := PrepareScene(scene, nil, profiles)
	if selected != nil || !errors.Is(err, cause) || err.Error() != "r profile rule: private profile cause" {
		t.Fatalf("lost original diagnostic/cause: %v", err)
	}
	if profiles["core"] != p {
		t.Fatal("later core override changed")
	}
}
func TestAdmissionCompiledGraphAndDescriptorConstraints(t *testing.T) {
	registry := testRegistry(t)
	frozen, err := LoadCompiledDescriptor(registry.descriptor)
	if err != nil || frozen.Hash != registry.Hash {
		t.Fatalf("graph drift: %v", err)
	}
	for _, data := range [][]byte{nil, {}, []byte("source proto"), {0x0a, 0x02, 0x08, 0x01}} {
		if _, err := LoadCompiledDescriptor(data); err == nil {
			t.Fatal("invalid compiled graph accepted")
		}
	}
	source := filepath.Join(t.TempDir(), "types.proto")
	text := `syntax="proto3";package typed;import "google/protobuf/timestamp.proto";message Request {string snake_field=1;repeated string list=2;map<string,string> entries=3;google.protobuf.Timestamp time=4;}message Response{bytes bytes_value=1;enum Kind{NONE=0;ONE=1;}Kind kind=2;}service Probe{rpc Get(Request)returns(Response);rpc Stream(Request)returns(stream Response);}`
	if err := os.WriteFile(source, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := LoadSchema(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, body, pointer string
		ok                  bool
	}{
		{"/typed.Probe/Get", `{"bytesValue":"YWJj","kind":"ONE"}`, "/snakeField", true},
		{"/typed.Probe/Get", `{"bytes_value":"YWJj","kind":1}`, "/snakeField", true},
		{"/typed.Probe/Get", `{"bytesValue":"!!"}`, "/snakeField", false},
		{"/typed.Probe/Get", `{"kind":"ABSENT"}`, "/snakeField", false},
		{"/typed.Probe/Stream", `{}`, "/snakeField", false},
		{"/typed.Probe/Get", `{}`, "/snake_field", false},
		{"/typed.Probe/Get", `{}`, "/list", false},
		{"/typed.Probe/Get", `{}`, "/entries", false},
		{"/typed.Probe/Get", `{}`, "/time", false},
	} {
		scene := Scene{ID: "scene", ProfileID: "core", Rules: []Rule{{ID: "r", Host: "fixture.invalid", Path: tc.path, Method: "POST", Protocol: "grpc", SchemaHash: r.Hash, Body: json.RawMessage(tc.body), RequestFields: map[string]json.RawMessage{tc.pointer: json.RawMessage(`"x"`)}}}}
		if _, _, err := PrepareScene(scene, r, RegisterProfiles()); (err == nil) != tc.ok {
			t.Fatalf("constraint mismatch %+v: %v", tc, err)
		}
	}
}
