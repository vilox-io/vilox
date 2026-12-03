package bilibili

import (
	"context"
	"encoding/json"
	"testing"

	"google.golang.org/protobuf/reflect/protoregistry"
)

func TestHassanLibraryMergesRecordsUnderOnePath(t *testing.T) {
	protocol, err := NewProtocol(new(protoregistry.Files))
	if err != nil {
		t.Fatal(err)
	}
	records := []json.RawMessage{
		json.RawMessage(`{"id":551,"comment":"暂停广告","status":0,"path":"/x/v1/play","scene":"暂停广告","request":{"host":"api.test","method":"get"},"response":{"code":200,"body":"{\"ad\":1}","header":{"content-type":"application/json"}}}`),
		json.RawMessage(`{"id":687,"comment":"暂停1","status":1,"path":"/x/v1/play","scene":"其它","request":{"host":"api.test","method":"get"},"response":{"code":201,"body":"{\"ad\":2}","header":{"content-type":"application/json"}}}`),
	}
	export, err := protocol.HassanLibrary(context.Background(), records)
	if err != nil {
		t.Fatal(err)
	}
	if len(export.Library.Rules) != 1 {
		t.Fatalf("rules = %d, want 1", len(export.Library.Rules))
	}
	rule := export.Library.Rules[0]
	if rule.Match.Host != "api.test" || rule.Match.Path != "/x/v1/play" || rule.Match.Method != "GET" {
		t.Fatalf("match = %#v", rule.Match)
	}
	if len(rule.Responses) != 2 {
		t.Fatalf("responses = %d, want 2", len(rule.Responses))
	}
	if rule.Responses[0].Name != "暂停广告" || rule.Responses[1].Name != "暂停1" {
		t.Fatalf("response names = %q, %q", rule.Responses[0].Name, rule.Responses[1].Name)
	}
	if len(export.Library.Scenes) != 3 {
		t.Fatalf("scenes = %d, want default plus two Hassan scenes", len(export.Library.Scenes))
	}
	selected := map[string]string{}
	for _, scene := range export.Library.Scenes {
		if raw, ok := scene.Selections[rule.RuleID]; ok {
			selected[scene.Name] = raw.(string)
		}
	}
	if selected["暂停广告"] != rule.Responses[0].ResponseID {
		t.Fatalf("暂停广告 selection = %q, want first response", selected["暂停广告"])
	}
	if selected["其它"] != rule.Responses[1].ResponseID {
		t.Fatalf("其它 selection = %q, want second response", selected["其它"])
	}
	if export.Library.ActiveSceneID == "" {
		t.Fatalf("library = %#v", export.Library)
	}
	raw, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	var output map[string]json.RawMessage
	if err := json.Unmarshal(raw, &output); err != nil {
		t.Fatal(err)
	}
	if string(output["skipped"]) != "[]" {
		t.Fatalf("skipped output = %s, want []", output["skipped"])
	}
	if _, exists := output["schemaVersion"]; exists {
		t.Fatalf("legacy schemaVersion in output: %s", raw)
	}
	if _, exists := output["sha256"]; exists {
		t.Fatalf("legacy sha256 in output: %s", raw)
	}
}

func TestHassanLibrarySkipsRequestHeaderRules(t *testing.T) {
	protocol, err := NewProtocol(new(protoregistry.Files))
	if err != nil {
		t.Fatal(err)
	}
	records := []json.RawMessage{
		json.RawMessage(`{"id":7,"comment":"注入请求头","status":0,"path":"/x/v1/filter","scene_type":2,"request":{"host":"api.test","method":"get"},"modify":{"header":{"x-test":"1"}}}`),
	}
	export, err := protocol.HassanLibrary(context.Background(), records)
	if err != nil {
		t.Fatal(err)
	}
	if len(export.Library.Rules) != 0 {
		t.Fatalf("rules = %d, want 0", len(export.Library.Rules))
	}
	if len(export.Skipped) != 1 || export.Skipped[0].Name != "注入请求头" {
		t.Fatalf("skipped = %#v", export.Skipped)
	}
}
