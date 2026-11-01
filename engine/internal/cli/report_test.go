package cli

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestJUnitRetainsOriginalFailureEnvironmentAndSkippedMeaning(t *testing.T) {
	report := contracts.RunReport{WorkspaceID: "workspace", ManifestHash: "original", Run: contracts.Run{RunID: "run", Verdict: contracts.Verdict{Headline: "fail", ExitCode: 1}}, Matrix: []contracts.CaseResult{
		{TestID: "pass", Title: "a < b & c", DeviceID: "d", Applicable: true, Status: "executed", Verdict: contracts.Verdict{Headline: "pass"}},
		{TestID: "fail", DeviceID: "d", Applicable: true, Status: "executed", Verdict: contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"assertion failed"}}},
		{TestID: "environment", DeviceID: "d", Applicable: true, Status: "failed", Verdict: contracts.Verdict{Headline: "incomplete", ExitCode: 3}},
		{TestID: "skip", DeviceID: "d", Applicable: false, Status: "skip"},
	}}
	raw, err := JUnit(report)
	if err != nil {
		t.Fatal(err)
	}
	var suite junitSuite
	if err := xml.Unmarshal(raw, &suite); err != nil {
		t.Fatal(err)
	}
	if suite.Tests != 4 || suite.Failures != 1 || suite.Errors != 1 || suite.Skipped != 1 || suite.Cases[0].Name != "a < b & c [d]" {
		t.Fatal(string(raw))
	}
	report.Matrix = report.Matrix[:1]
	report.Run.Verdict = contracts.Verdict{Headline: "incomplete", ExitCode: 3, Reasons: []string{"cleanup_unknown"}}
	raw, err = JUnit(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(raw, &suite); err != nil {
		t.Fatal(err)
	}
	if suite.Tests != 2 || suite.Errors != 1 {
		t.Fatal("run failure was a green JUnit", string(raw))
	}
}
func TestReporterReadsSealRatherThanMutableEnvelopeVerdict(t *testing.T) {
	original := map[string]any{"workspaceId": "w", "run": contracts.Run{RunID: "r", WorkspaceID: "w", SealedAt: "sealed", Verdict: contracts.Verdict{Headline: "incomplete", ExitCode: 3}}, "originalValue": json.Number("9007199254740993")}
	payload, _ := json.MarshalIndent(original, "", "  ")
	hash := sha256.Sum256(payload)
	envelope := map[string]any{"manifestHash": hex.EncodeToString(hash[:]), "sealedPayloadBase64": base64.StdEncoding.EncodeToString(payload), "run": contracts.Run{RunID: "r", Verdict: contracts.Verdict{Headline: "pass"}}}
	raw, _ := json.Marshal(envelope)
	report, err := SealedReport(raw, "w", "r")
	if err != nil || report.Run.Verdict.Headline != "incomplete" || report.Run.Verdict.ExitCode != 3 || report.SealedPayloadBase64 != envelope["sealedPayloadBase64"] {
		t.Fatal(report, err)
	}
	if _, err := SealedReport(raw, "foreign", "r"); err == nil {
		t.Fatal("cross workspace report accepted")
	}
	envelope["manifestHash"] = "changed"
	raw, _ = json.Marshal(envelope)
	if _, err := SealedReport(raw, "w", "r"); err == nil {
		t.Fatal("corrupt report accepted")
	}
}
func TestWatchTracksSourceAndFixturesAndExcludesReports(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "test.vilox.ts")
	fixture := filepath.Join(root, "response.json")
	os.WriteFile(source, []byte("test v1"), 0600)
	os.WriteFile(fixture, []byte("{}"), 0600)
	before, err := WatchSnapshot(context.Background(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	reports := filepath.Join(root, "test-results")
	os.Mkdir(reports, 0700)
	os.WriteFile(filepath.Join(reports, "report.json"), []byte("generated"), 0600)
	unchanged, err := WatchSnapshot(context.Background(), root, "")
	if err != nil || unchanged != before {
		t.Fatal("report caused rerun", err)
	}
	os.WriteFile(fixture, []byte(`{"new":true}`), 0600)
	changed, err := WaitForChange(context.Background(), root, "", before)
	if err != nil || changed == before {
		t.Fatal("fixture change lost", err)
	}
	os.Remove(source)
	deleted, err := WatchSnapshot(context.Background(), root, "")
	if err != nil || deleted == changed {
		t.Fatal("deletion lost", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := WaitForChange(ctx, root, "", deleted); err == nil {
		t.Fatal("cancelled watch did not stop")
	}
}

func TestJUnitIdentifiesSameAuthorTestUnderItsFrozenProject(t *testing.T) {
	for _, project := range []string{"android-main", "android-second"} {
		report := contracts.RunReport{Run: contracts.Run{RunID: "run", DefinitionHash: "frozen-" + project}, Definition: map[string]any{"selectedProject": map[string]any{"name": project, "platform": "android"}}, Matrix: []contracts.CaseResult{{TestID: "same-author-test", Title: "same", DeviceID: "same-device", Applicable: true}}}
		body, err := JUnit(report)
		if err != nil {
			t.Fatal(err)
		}
		var suite junitSuite
		if err := xml.Unmarshal(body, &suite); err != nil || suite.Cases[0].Class != project+":same-author-test" {
			t.Fatal(string(body), err)
		}
		properties := map[string]string{}
		for _, property := range suite.Properties {
			properties[property.Name] = property.Value
		}
		if properties["vilox.project"] != project || properties["vilox.definitionHash"] != "frozen-"+project || properties["vilox.platform"] != "android" {
			t.Fatal(properties)
		}
	}
}
