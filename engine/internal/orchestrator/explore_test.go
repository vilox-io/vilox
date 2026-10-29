package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	ev, err := evidence.New(s)
	if err != nil {
		t.Fatal(err)
	}
	p, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	a := authority.New(s, ev, []providers.Provider{p})
	if _, err = a.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = a.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	n := netplane.New(s, ev)
	defer n.Close()
	o := New(s, a, authz.New(s), ev, n, nil)
	g := model.New(s, ev)
	var calls atomic.Int32
	var promptsMu sync.Mutex
	prompts := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readGoalDecision(t, r)
		promptsMu.Lock()
		prompts = append(prompts, string(body.Input))
		promptsMu.Unlock()
		prefix := "Finish goal"
		if calls.Add(1) == 1 {
			prefix = "tap id=\"login\""
			time.Sleep(5100 * time.Millisecond)
		}
		writeGoalDecision(t, w, body, prefix)
	}))
	defer server.Close()
	if _, err = configureModelConnection(ctx, g, "w", model.Config{WorkspaceID: "w", ConnectionID: "primary", Protocol: "openai-decisions", Provider: "local", Endpoint: server.URL, Model: "local-test-only"}, "decide"); err != nil {
		t.Fatal(err)
	}

	o.SetModel(g)
	run, err := o.Explore(ctx, "w", []string{"fake-device"}, contracts.GoalSpec{Goal: "tap fixture then finish"}, nil)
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
	if len(prompts) != 2 {
		t.Fatal("unexpected decision call count", len(prompts))
	}
	for index, prompt := range prompts {
		var messages []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal([]byte(prompt), &messages); err != nil || len(messages) != 1 || len(messages[0].Content) != 1 {
			t.Fatal("decision input changed", err)
		}
		var state struct {
			RecentPublicResults []publicActionRecord `json:"recentPublicResults"`
		}
		if err := json.Unmarshal([]byte(messages[0].Content[0].Text), &state); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			if len(state.RecentPublicResults) != 0 {
				t.Fatal("history was invented before an action", state)
			}
		} else if len(state.RecentPublicResults) != 1 || state.RecentPublicResults[0].Operation != "tap" || state.RecentPublicResults[0].Result != "settled_ok" || len(state.RecentPublicResults[0].EvidenceRefs) == 0 {
			t.Fatal("completed history was not carried to the next decision", state)
		}
	}
}

func TestExplorationDraftKeepsUniqueSelectorsAndInputMode(t *testing.T) {
	complete := true
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &complete, Tree: []contracts.UINode{
		{NodeID: "first", ID: "row", Text: "shared"},
		{NodeID: "second", ID: "row", Text: "other"},
		{NodeID: "third", ID: "other-row", Text: "shared"},
	}, Projection: "combined"}
	params := stableExplorationParams("type", map[string]any{"selector": map[string]any{"nodeId": "first"}, "text": "a"}, observation, observation, map[string]any{"selector": map[string]any{"nodeId": "first"}})
	resolved, err := uiselect.Resolve(observation, object(params, "selector"))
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
	observation.Tree[1].Text = "other"
	if params := stableExplorationParams("type", map[string]any{"selector": map[string]any{"nodeId": "first"}, "text": boundarySecret}, observation, observation, map[string]any{"selector": map[string]any{"nodeId": "first"}}); params == nil || params["text"] != boundarySecret {
		t.Fatal("original input literal lost", params)
	}

}

func TestExplorationDraftPreservesValidatedPortableRelations(t *testing.T) {
	complete := true
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &complete, Tree: []contracts.UINode{
		{NodeID: "capture:root", ID: "list", Children: []contracts.UINode{
			{NodeID: "capture:first", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "capture:first-key", ID: "sku", Text: "SKU-A"}}},
			{NodeID: "capture:second", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "capture:second-key", ID: "sku", Text: "SKU-B"}}},
		}},
	}, Projection: "combined"}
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
	resolved, err := uiselect.Resolve(observation, params["selector"])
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
	}, Projection: "combined"}
	current := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &complete, Tree: []contracts.UINode{
		{NodeID: "new:first", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "new:sku-b", ID: "sku", Text: "SKU-B"}}},
		{NodeID: "new:second", ID: "row", Text: "", Children: []contracts.UINode{{NodeID: "new:sku-a", ID: "sku", Text: "SKU-A"}}},
	}, Projection: "combined"}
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
