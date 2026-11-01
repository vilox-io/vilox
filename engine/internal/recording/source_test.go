package recording

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordedAssertionIsRequiredThroughActualWorkerFreezeAndVerificationPlan(t *testing.T) {
	ctx := context.Background()
	s, p, _, h := fixture(t)
	rec, e := s.Start(ctx, "w", "owner", h.HoldID, "断言 \"保留\"\n🙂")
	if e != nil {
		t.Fatal(e)
	}
	observation := observed(t, s, h)
	result, e := s.Input(ctx, "w", "owner", Request{RecordingID: rec.RecordingID, OperationID: "required-visible", Operation: "assert", ObservationID: observation.ObsID, Params: map[string]any{"selector": map[string]any{"id": "login"}, "condition": "visible"}})
	if e != nil || result.Assertion.Status != "matched" || len(result.Recording.Steps) != 1 {
		t.Fatal(result, e)
	}
	stopped, e := s.Stop(ctx, "w", "owner", rec.RecordingID)
	if e != nil || stopped.State != "stopped" {
		t.Fatal(stopped, e)
	}
	if !strings.Contains(stopped.Source, `requires: {"required-visible":"ui"}`) || !strings.Contains(stopped.Source, `expect(context.ui.locator({"id":"login"}), "required-visible")`) {
		t.Fatal(stopped.Source)
	}
	node, e := exec.LookPath("node")
	if e != nil {
		t.Fatal(e)
	}
	bootstrap, e := filepath.Abs("../../../worker/dist/runner.js")
	if e != nil {
		t.Fatal(e)
	}
	sup := &workersup.Supervisor{Store: s.Store, Node: node, Bootstrap: bootstrap}
	t.Cleanup(func() { sup.Close(context.Background()) })
	var workspace contracts.Workspace
	_, e = s.Store.Get(ctx, "workspace", "w", &workspace)
	if e != nil {
		t.Fatal(e)
	}
	workspace.Root = t.TempDir()
	if e = s.Store.Put(ctx, "workspace", "w", "w", workspace); e != nil {
		t.Fatal(e)
	}
	o := &orchestrator.Orchestrator{Store: s.Store, Workers: sup, Authority: s.Authority}
	version, e := o.Freeze(ctx, "w", stopped.Draft.CaseID, "", &stopped.Draft.Revision, "")
	if e != nil {
		t.Fatal("actual TypeScript freeze", e)
	}
	var definition workersup.Definition
	_, e = s.Store.GetInWorkspace(ctx, "definition", version.DefinitionHash, "w", &definition)
	if e != nil {
		t.Fatal(e)
	}
	if len(definition.Manifest) != 1 || string(definition.Manifest[0].Options.Requires["required-visible"]) != `"ui"` {
		t.Fatal(definition.Manifest)
	}
	raw, e := os.ReadFile(definition.SnapshotPath)
	if e != nil {
		t.Fatal(e)
	}
	snapshot, e := workersup.VerifySnapshot(raw)
	if e != nil {
		t.Fatal(e)
	}
	if workersup.Hash(raw) != definition.SnapshotHash || len(snapshot.Manifest) != 1 || string(snapshot.Manifest[0].Options.Requires["required-visible"]) != `"ui"` {
		t.Fatal("snapshot omitted assertion", snapshot.Hash)
	}
	planned, e := o.SubmitVerification(ctx, "w", "", nil, "", definition.DefinitionHash, []string{h.DeviceID}, "", nil, nil, false, nil, false, nil, nil, "")
	if e != nil || planned["state"] != "planned" {
		t.Fatal(planned, e)
	}
	manifest, _ := json.Marshal(definition.Manifest)
	if !strings.Contains(string(manifest), `"required-visible":"ui"`) || len(p.Commands()) != 0 {
		t.Fatal("planning lost required assertion or dispatched", string(manifest), p.Commands())
	}
}

func TestPortableRecordingNormalizationRejectsUnknownAmbiguousAndProtectedTargets(t *testing.T) {
	s, _, _, h := fixture(t)
	o := observed(t, s, h)
	for _, scenario := range []struct {
		name   string
		change func(*contracts.Observation)
		params map[string]any
	}{
		{"partial tree", func(o *contracts.Observation) { v := false; o.TreeComplete = &v }, map[string]any{"selector": map[string]any{"id": "login"}}},
		{"ambiguous", func(o *contracts.Observation) {
			n := o.Tree[0]
			n.NodeID = "other-login"
			n.ID = "login"
			o.Tree = append(o.Tree, n)
		}, map[string]any{"selector": map[string]any{"id": "login"}}},
		{"unknown competing id", func(o *contracts.Observation) {
			n := o.Tree[0]
			n.NodeID = "unknown"
			n.ID = ""
			n.UnavailableFields = []string{"id"}
			o.Tree = append(o.Tree, n)
		}, map[string]any{"selector": map[string]any{"id": "login"}}},
		{"unsupported selector", func(o *contracts.Observation) {}, map[string]any{"selector": map[string]any{"imaginary": "login"}}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			raw, _ := json.Marshal(o)
			var copy contracts.Observation
			json.Unmarshal(raw, &copy)
			scenario.change(&copy)
			if params, e := normalize("tap", scenario.params, copy); e == nil {
				t.Fatal("unproven selector was recorded", params)
			}
		})
	}
	normalized, e := normalize("tap", map[string]any{"selector": map[string]any{"id": "login"}}, o)
	if e != nil || literal(normalized["selector"]) != `{"id":"login"}` {
		t.Fatal(normalized, e)
	}
	for _, value := range []any{"false", 1, nil} {
		if _, e := normalize("type", map[string]any{"selector": map[string]any{"id": "login"}, "text": "exact 值", "replace": value}, o); value != nil && e == nil {
			t.Fatal("invalid replace", value)
		}
	}
	for _, value := range []any{false, true} {
		params, e := normalize("assert", map[string]any{"selector": map[string]any{"id": "login"}, "condition": "checked", "expected": value}, o)
		if e != nil || params["expected"] != value {
			t.Fatal(params, e)
		}
	}
	protected := o
	protected.Tree = []contracts.UINode{{NodeID: "secret", Text: "protected", InputProtection: "protected"}}
	complete := true
	protected.TreeComplete = &complete
	if p, e := normalize("tap", map[string]any{"selector": map[string]any{"nodeId": "secret"}}, protected); e == nil {
		t.Fatal("protected text became portable identity", p)
	}
	for _, params := range []map[string]any{{"from": []int{0, 0}, "to": []int{9000, 1}}, {"from": []int{0}, "to": []int{1, 1}}, {"from": []int{0, 0}, "to": []int{1, 1}, "durationMs": 1}} {
		if _, e := normalize("swipe", params, o); e == nil {
			t.Fatal("unrepresentable swipe", params)
		}
	}
}
