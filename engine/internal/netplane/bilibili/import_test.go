package bilibili_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/netplane/bilibili"
)

func TestSceneImportKeepsSourceAndFailures(t *testing.T) {
	protocol, _ := businessProtocol(t)
	records := []json.RawMessage{json.RawMessage(`{"id":1,"comment":"Valid","status":0,"path":"/v1/feed","request":{"host":"fixture.invalid"},"response":{"code":201,"body":"{\"id\":9223372036854775807}","header":{"x-source":["one","two"]}}}`), json.RawMessage(`{"id":2,"status":1,"path":"","request":{},"response":{}}`)}
	result, err := protocol.HassanScenes(context.Background(), records)
	if err != nil || result.Status != "partial" || len(result.Scenes) != 2 || len(result.Scenes[0].Rules) != 1 || !result.Scenes[0].Enabled || result.Scenes[1].Error == nil || len(result.Scenes[1].Rules) != 0 {
		t.Fatal(result, err)
	}
	rule := result.Scenes[0].Rules[0]
	if rule.Status != 201 || len(rule.Headers["x-source"]) != 2 || !strings.Contains(rule.Body, "9223372036854775807") {
		t.Fatal(rule)
	}
	directory := t.TempDir()
	file := filepath.Join(directory, "fixture.invalid", "v1", "feed")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte(`{"id":9223372036854775807}`)
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	imported, err := protocol.LegacyDirectory(context.Background(), directory)
	if err != nil || imported.Status != "decoded" || imported.Scenes[0].Rules[0].Path != "/v1/feed" || imported.Scenes[0].Rules[0].Body != string(original) {
		t.Fatal(imported, err)
	}
	after, _ := os.ReadFile(file)
	if string(after) != string(original) {
		t.Fatal("source changed")
	}
	if err := os.Symlink(file, filepath.Join(directory, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := protocol.LegacyDirectory(context.Background(), directory); err == nil {
		t.Fatal("linked import accepted")
	}
}
func TestCorrelationIsExplicitAtomicAndLossless(t *testing.T) {
	input := bilibili.CorrelationInput{Body: json.RawMessage(`{"id":9223372036854775807,"data":{"ad_cb":"old","request_id":"old"}}`), ID: "unique-fixture", Targets: []bilibili.CorrelationTarget{{AdCB: "/data/ad_cb", RequestID: "/data/request_id", Prefix: "popular-"}}}
	result, err := bilibili.InjectCorrelation(input)
	if err != nil || !strings.Contains(string(result.Body), "9223372036854775807") || !strings.Contains(string(result.Body), "popular-unique-fixture") {
		t.Fatal(result, err)
	}
	input.Targets[0].RequestID = "/absent"
	if _, err := bilibili.InjectCorrelation(input); err == nil {
		t.Fatal("created missing request id")
	}
	report := bilibili.AdvertisingReport{Reports: []json.RawMessage{json.RawMessage(`{"ad_cb":"other","event":"show"}`), json.RawMessage(`{"ad_cb":"unique-fixture","event":"show","resource_id":9223372036854775807}`), json.RawMessage(`{"ad_cb":"unique-fixture","event":"click"}`)}}
	matches, err := bilibili.QueryAdvertising(report, bilibili.AdvertisingQuery{CorrelationID: "unique-fixture", Event: "show", Expected: map[string]json.RawMessage{"resource_id": json.RawMessage(`9223372036854775807`)}})
	if err != nil || matches.Count != 1 {
		t.Fatal(matches, err)
	}
}

func TestHassanHostAlternationRegexAndInjectionIntent(t *testing.T) {
	protocol, _ := businessProtocol(t)
	result, err := protocol.HassanScenes(context.Background(), []json.RawMessage{json.RawMessage(`{"status":0,"path":"reg:/v1/.*","request":{"host":"one.invalid|two.invalid"},"response":{"body":"ok"}}`), json.RawMessage(`{"status":0,"scene_type":2,"path":"/v1","request":{"host":"fixture.invalid"},"modify":{"header":{"x1-bilispy-color":"fixture"}}}`), json.RawMessage(`{"status":0,"scene_type":2,"path":"/mixed","modify":{"header":{"x1-bilispy-color":"fixture"}},"response":{"body":"ok"}}`)})
	if err != nil || result.Status != "partial" || len(result.Scenes[0].Rules) != 2 || result.Scenes[0].Rules[0].PathRegex != "^(?:/v1/.*)" || result.Scenes[0].Rules[1].Host != "two.invalid" {
		t.Fatal(result, err)
	}
	second := result.Scenes[1]
	if second.Error != nil || len(second.Rules) != 1 || second.Rules[0].Action != "requestHeaders" || second.Rules[0].RequestHeaderOverrides["x1-bilispy-color"][0] != "fixture" || len(second.Rules[0].RequestHeaders) != 0 || len(second.SourceRecord) == 0 {
		t.Fatal(second)
	}
	if mixed := result.Scenes[2]; mixed.Error == nil || len(mixed.Rules) != 0 || !strings.Contains(mixed.Error.Message, "FILTER_RESPONSE_CONFLICT") || len(mixed.SourceRecord) == 0 {
		t.Fatal("mixed response was silently discarded", mixed)
	}
}

func TestHassanRequestFilterRejectsAmbiguousAndUnsafeRecords(t *testing.T) {
	protocol, _ := businessProtocol(t)
	for _, raw := range []string{
		`{"status":0,"scene_type":2,"path":"/v1","modify":{"header":{}}}`,
		`{"status":0,"scene_type":2,"path":"/v1","modify":{"header":{"Host":"other.invalid"}}}`,
		`{"status":0,"scene_type":2,"path":"/v1","modify":{"header":{"X-Value":"one","x-value":"two"}}}`,
		`{"status":0,"scene_type":2,"path":"/v1","modify":{"header":{"X-Value":"bad\r\nheader"}}}`,
		`{"status":0,"scene_type":2,"path":"/v1","modify":{"header":{"X-Value":null}}}`,
		`{"status":0,"scene_type":0,"path":"/v1","modify":{"header":{"X-Value":"one"}}}`,
		`{"status":0,"scene_type":2,"path":"/v1","modify":{"header":{"X-Value":"one"}},"response":{"code":200}}`,
		`{"status":0,"scene_type":2,"path":"/v1","modify":{"header":{"X-Value":"one"}},"response":{"body":""}}`,
	} {
		result, err := protocol.HassanScenes(context.Background(), []json.RawMessage{json.RawMessage(raw)})
		if err != nil || result.Status != "partial" || len(result.Scenes) != 1 || result.Scenes[0].Error == nil || len(result.Scenes[0].Rules) != 0 || string(result.Scenes[0].SourceRecord) != raw {
			t.Fatal("unrepresentable source became an active rule", result, err)
		}
	}
}
