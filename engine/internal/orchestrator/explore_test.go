package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/privacy"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestExplorationUsesBoundAttemptAndOnlyReturnsLifecycleSuccess(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	keys := privacy.NewMemoryKeys()
	priv := privacy.New(keys)
	ev, err := evidence.New(s, priv)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	a := authority.New(s, ev, priv, []providers.Provider{p})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{"modelEgress": "local-only"}}); err != nil {
		t.Fatal(err)
	}
	n := netplane.New(s, ev, priv)
	defer n.Close()
	o := New(s, a, authz.New(s, keys), ev, n, nil, priv)
	g := model.New(s, priv, ev)
	var calls atomic.Int32
	var promptsMu sync.Mutex
	prompts := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		prompt, _ := json.Marshal(request["messages"])
		promptsMu.Lock()
		prompts = append(prompts, string(prompt))
		promptsMu.Unlock()
		response := `{"action":"tap","params":{"selector":{"id":"login"}},"publicExplanation":"fixture only","evidenceRefs":[]}`
		switch calls.Add(1) {
		case 3:
			response = `{"action":"finish","params":{},"publicExplanation":"fixture observed","evidenceRefs":[]}`
		case 2:
			response = `{"action":"wait","params":{},"publicExplanation":"wait for fixture","evidenceRefs":[]}`
		default:
			// A real model can outlive the native capture's five-second input
			// budget. Its target must be refreshed and rebound after inference.
			time.Sleep(5100 * time.Millisecond)
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, response)
	}))
	defer server.Close()
	if err = s.Put(ctx, "model_config", "w:planner", "w", model.Config{WorkspaceID: "w", Role: "planner", Provider: "local", Endpoint: server.URL, Model: "local-test-only", Budget: model.Budget{MaxSteps: 4, MaxTokens: 100000, MaxWallMs: 20000, MaxOutputTokens: 100}}); err != nil {
		t.Fatal(err)
	}
	run, err := o.Explore(ctx, "w", []string{"fake-device"}, "tap fixture then finish", nil, g)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(20 * time.Second)
	for run.SealedAt == "" {
		wake := s.Wake()
		run, err = o.Status(ctx, "w", run.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if run.SealedAt != "" {
			break
		}
		select {
		case <-wake:
		case <-deadline:
			t.Fatal("exploration did not seal")
		}
	}
	if run.Verdict.Headline != "explored" || run.Verdict.ExitCode != 0 {
		t.Fatal(run.Verdict)
	}
	inputs, err := a.Inputs(ctx, run.RunID)
	if err != nil || len(inputs) != 1 || inputs[0].Settlement != "settled_ok" {
		t.Fatal(inputs, err)
	}
	var attempt contracts.Attempt
	if _, err = s.Get(ctx, "attempt", run.AttemptIDs[0], &attempt); err != nil || attempt.HoldID == "" || attempt.DefinitionHash != run.DefinitionHash {
		t.Fatal(attempt, err)
	}
	if attempt.GeneratedDraft.CaseID == "" || attempt.GeneratedDraft.Revision != 1 {
		t.Fatal("exploration did not publish its exact generated draft", attempt.GeneratedDraft)
	}
	var draft contracts.CaseDraft
	if revision, err := s.GetInWorkspace(ctx, "case_draft", attempt.GeneratedDraft.CaseID, "w", &draft); err != nil || revision != 1 {
		t.Fatal(draft, revision, err)
	}
	origin := draft.ExplorationOrigin
	if origin.RunID != run.RunID || origin.AttemptID != attempt.AttemptID || origin.DeviceID != attempt.DeviceID || origin.DefinitionHash != run.DefinitionHash || origin.RecordedRevision != 1 || !sameVerificationSnapshot(origin.EvidenceRefs, attempt.EvidenceRefs) {
		t.Fatal("draft origin differs from its sealed producing Attempt", origin, attempt)
	}
	var flow map[string]any
	if err := json.Unmarshal([]byte(draft.Source), &flow); err != nil {
		t.Fatal("exploration fabricated business expectations", draft.Source, err)
	}
	if requires, ok := flow["requires"].(map[string]any); !ok || len(requires) != 0 {
		t.Fatal("recorded exploration lost its explicitly empty requirements", flow)
	}
	report, err := o.Report(ctx, "w", run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	var reportView struct{ Attempts []contracts.Attempt }
	reportBytes, err := json.Marshal(report)
	if err != nil || contracts.DecodeJSON(reportBytes, &reportView) != nil || len(reportView.Attempts) != 1 || reportView.Attempts[0].GeneratedDraft != attempt.GeneratedDraft || reportView.Attempts[0].Verdict.Headline != "explored" {
		t.Fatal("sealed report lost or changed exploration provenance", report, err)
	}
	promptsMu.Lock()
	defer promptsMu.Unlock()
	if len(prompts) != 3 || strings.Contains(prompts[0], "Recent public results") ||
		!strings.Contains(prompts[1], "operation=tap; result=settled_ok; publicExplanation=fixture only") ||
		!strings.Contains(prompts[2], "operation=wait; result=completed; publicExplanation=wait for fixture") {
		t.Fatal("model did not receive only the preceding completed public records")
	}
}

func TestExplorationDraftKeepsUniqueSelectorsAndInputMode(t *testing.T) {
	complete := true
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &complete, Tree: []contracts.UINode{
		{NodeID: "first", ID: "row", Text: "shared"},
		{NodeID: "second", ID: "row", Text: "other"},
		{NodeID: "third", ID: "other-row", Text: "shared"},
	}}
	params := stableExplorationParams("type", map[string]any{"selector": map[string]any{"nodeId": "first"}, "text": "a"}, observation, observation, map[string]any{"selector": map[string]any{"nodeId": "first"}})
	resolved, err := authority.ResolveSelector(observation, object(params, "selector"))
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 || getString(object(params, "selector"), "nodeId") != "" {
		t.Fatal(params)
	}
	step := explorationStep("type", params).(map[string]any)
	if object(step, "type")["replace"] != false || object(step, "type")["value"] != "a" {
		t.Fatal(step)
	}
	params["replace"] = true
	step = explorationStep("type", params).(map[string]any)
	if object(step, "type")["replace"] != true {
		t.Fatal(step)
	}
	observation.Tree[1].Text = "shared"
	if params := stableExplorationParams("tap", map[string]any{"selector": map[string]any{"nodeId": "first"}}, observation, observation, map[string]any{"selector": map[string]any{"nodeId": "first"}}); params != nil {
		t.Fatal("ambiguous replay selector was frozen", params)
	}
	observation.Tree[0].Sensitive = true
	if params := stableExplorationParams("type", map[string]any{"selector": map[string]any{"nodeId": "first"}, "text": "private"}, observation, observation, map[string]any{"selector": map[string]any{"nodeId": "first"}}); params != nil {
		t.Fatal("sensitive literal entered an exploration draft")
	}
}

func TestExplorationDraftPreservesValidatedPortableRelations(t *testing.T) {
	complete := true
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &complete, Tree: []contracts.UINode{
		{NodeID: "capture:root", ID: "list", Children: []contracts.UINode{
			{NodeID: "capture:first", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "capture:first-key", ID: "sku", Text: "SKU-A"}}},
			{NodeID: "capture:second", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "capture:second-key", ID: "sku", Text: "SKU-B"}}},
		}},
	}}
	selector := map[string]any{"kind": "filter", "locator": map[string]any{"id": "row"}, "has": map[string]any{"id": "sku", "text": "SKU-A"}}
	params := stableExplorationParams("tap", map[string]any{"selector": selector}, observation, observation, map[string]any{"selector": map[string]any{"nodeId": "capture:first"}})
	if params == nil {
		t.Fatal("successfully resolved portable relation was discarded")
	}
	want, _ := json.Marshal(selector)
	saved, _ := json.Marshal(params["selector"])
	if string(want) != string(saved) {
		t.Fatal("relation changed during recording", string(saved))
	}
	// Recording never keeps a live caller-owned selector object.
	selector["has"].(map[string]any)["text"] = "SKU-B"
	// The same source must resolve the next actual capture's retained identity,
	// without carrying the previous node ID or widening into the other row.
	observation.Tree[0].NodeID = "next:root"
	for index := range observation.Tree[0].Children {
		observation.Tree[0].Children[index].NodeID = fmt.Sprintf("next:row:%d", index)
		observation.Tree[0].Children[index].Children[0].NodeID = fmt.Sprintf("next:key:%d", index)
	}
	resolved, err := authority.ResolveSelector(observation, params["selector"])
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 || resolved.Nodes[0].NodeID != "next:row:0" {
		t.Fatal(resolved, err)
	}
	selector["has"].(map[string]any)["text"] = "SKU-A"
	selector["locator"] = map[string]any{"kind": "descendant", "ancestor": map[string]any{"nodeId": "next:root"}, "locator": map[string]any{"id": "row"}}
	if params := stableExplorationParams("tap", map[string]any{"selector": selector}, observation, observation, map[string]any{"selector": map[string]any{"nodeId": "next:row:0"}}); params != nil {
		t.Fatal("nested capture reference was frozen", params)
	}
	observation.TreeComplete = nil
	if params := stableExplorationParams("tap", map[string]any{"selector": map[string]any{"id": "row"}}, observation, observation, map[string]any{"selector": map[string]any{"nodeId": "next:row:0"}}); params != nil {
		t.Fatal("unverified match set was recorded", params)
	}
}

func TestExplorationDraftMustMatchActualFreshTarget(t *testing.T) {
	complete := true
	original := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &complete, Tree: []contracts.UINode{
		{NodeID: "old:first", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "old:sku-a", ID: "sku", Text: "SKU-A"}}},
		{NodeID: "old:second", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "old:sku-b", ID: "sku", Text: "SKU-B"}}},
	}}
	current := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &complete, Tree: []contracts.UINode{
		{NodeID: "new:first", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "new:sku-b", ID: "sku", Text: "SKU-B"}}},
		{NodeID: "new:second", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "new:sku-a", ID: "sku", Text: "SKU-A"}}},
	}}
	source := map[string]any{"selector": map[string]any{"kind": "filter", "locator": map[string]any{"id": "row"}, "has": map[string]any{"id": "sku", "text": "SKU-A"}}}
	if params := stableExplorationParams("tap", source, original, current, map[string]any{"selector": map[string]any{"nodeId": "new:first"}}); params != nil {
		t.Fatal("relation now selects a different row from the actual successful input", params)
	}
	if params := stableExplorationParams("tap", source, original, current, map[string]any{"selector": map[string]any{"nodeId": "new:second"}}); params == nil {
		t.Fatal("validated relation was rejected despite matching the current actual target")
	}
	current.TreeComplete = nil
	if params := stableExplorationParams("tap", source, original, current, map[string]any{"selector": map[string]any{"nodeId": "new:second"}}); params != nil {
		t.Fatal("incomplete current capture was promoted into a replayable selector", params)
	}
}
