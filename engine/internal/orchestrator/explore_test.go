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
	"dev.vilox/engine/internal/workersup"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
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
	if err = s.Put(ctx, "workspace", "w", "w", contracts.Workspace{WorkspaceID: "w", Root: t.TempDir(), Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{}}); err != nil {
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
	preparation, err := o.PrepareExploration(ctx, "w", []string{"fake-device"}, contracts.ExplorationSpec{Goal: "tap fixture then finish"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := o.Explore(ctx, "w", preparation.DefinitionHash, nil)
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
	definition := collectGoalTestSource(t, o, "w", draft.Source)
	registered := definition.Manifest[0]
	if draft.SourceKind != "typescript" || registered.Title != "tap fixture then finish" || registered.Options.Requires == nil || len(registered.Options.Requires) != 0 {
		t.Fatal("recorded exploration changed its goal or fabricated business requirements", draft, registered)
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
	yes := true
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &yes, Projection: contracts.ObserveTree,
		Viewport: map[string]any{"physicalSize": []int64{400, 800}}, Tree: []contracts.UINode{
			{NodeID: "first", ID: "field", Text: "unique", Bounds: []int64{0, 0, 400, 100}, Enabled: true, Visible: &yes, Editable: &yes},
			{NodeID: "second", ID: "field", Text: "other", Bounds: []int64{0, 100, 400, 200}, Enabled: true, Visible: &yes, Editable: &yes},
		}}
	text := boundarySecret + strings.Repeat("完整 Ω🙂", 100)
	request := contracts.GoalRequest{Goal: "Use the supplied exact input", Inputs: map[string]contracts.GoalInput{
		"append": {Text: text, Replace: false}, "replace": {Text: text, Replace: true},
	}}
	candidates, err := goalCandidates(observation, request, nil)
	if err != nil {
		t.Fatal(err)
	}
	steps := []contracts.GoalTraceStep{}
	for _, action := range goalActions(candidates, request) {
		if action.Operation != "type" || object(action.Params, "selector")["text"] != "unique" {
			continue
		}
		resolved, err := uiselect.Resolve(observation, action.Selector)
		input := request.Inputs[getString(action.Params, "inputRef")]
		if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 || resolved.Nodes[0].NodeID != "first" || !action.Portable || action.Params["text"] != text || action.Params["replace"] != input.Replace {
			t.Fatal("candidate lost its unique target or exact supplied input", action, resolved, err)
		}
		steps = append(steps, contracts.GoalTraceStep{Operation: action.Operation, Params: action.Params, Portable: action.Portable})
	}
	if len(steps) != 2 {
		t.Fatal("append and replace must remain separate complete choices", steps)
	}
	source, err := compileGoalTypeScript(contracts.GoalSpec{Goal: request.Goal, Inputs: request.Inputs}, contracts.GoalResult{Status: "explored", Steps: steps}, "")
	if err != nil {
		t.Fatal(err)
	}
	encodedText, _ := json.Marshal(text)
	if strings.Count(source, string(encodedText)) != 2 || !strings.Contains(source, `"replace":false`) || !strings.Contains(source, `"replace":true`) || strings.Contains(source, "nodeId") {
		t.Fatal("compiled input was truncated, changed mode or retained a capture handle", source)
	}
	o, workspace, _ := liveAgentAttempt(t)
	definition := collectGoalTestSource(t, o, workspace.WorkspaceID, source)
	if err := workersup.ValidateQualification(definition); err == nil || err.Error() != "QUALIFICATION_CHECK_REQUIRED" {
		t.Fatal("input-only exploration acquired a business verdict or lost its source-bound proof", err)
	}

	for _, state := range []string{"ambiguous", "incomplete"} {
		t.Run(state, func(t *testing.T) {
			observation.Tree[1].Text = "unique"
			if state == "incomplete" {
				observation.Tree[1].Text = "other"
				observation.TreeComplete = nil
			}
			candidates, err := goalCandidates(observation, request, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, candidate := range candidates {
				if candidate.Operation != "type" || candidate.Selector["nodeId"] != "first" {
					continue
				}
				if candidate.Portable {
					t.Fatal("unverified match set was promoted into a portable trace", candidate)
				}
				source, err := compileGoalTypeScript(contracts.GoalSpec{Goal: request.Goal, Inputs: request.Inputs}, contracts.GoalResult{Status: "explored", Steps: []contracts.GoalTraceStep{{Operation: "type", Params: map[string]any{"selector": candidate.Selector}, Portable: false}}}, "")
				if err != nil || strings.Contains(source, "nodeId") {
					t.Fatal("capture-local target was frozen", source, err)
				}
				calls := runCompiledAuthor(t, source, false)
				for _, call := range calls {
					if call.Params["operation"] == "agent.act" {
						params := call.Params["params"].(map[string]any)
						raw, _ := json.Marshal(request.Inputs)
						var expected any
						if err := json.Unmarshal(raw, &expected); err != nil || !reflect.DeepEqual(params["inputs"], expected) || params["goal"] != request.Goal {
							t.Fatal("model-dependent replay changed its actual goal or exact inputs", params, err)
						}
						return
					}
				}
				t.Fatal("nonportable trace was not rerun as a model-dependent goal", calls)
			}
			t.Fatal("current capture lost its nonportable live input candidate", candidates)
		})
	}
}

func TestExplorationDraftPreservesValidatedPortableRelations(t *testing.T) {
	yes := true
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &yes, Projection: contracts.ObserveTree,
		Viewport: map[string]any{"physicalSize": []int64{400, 800}}, Tree: []contracts.UINode{
			{NodeID: "capture:section-a", ID: "section-a", Bounds: []int64{0, 0, 400, 400}, Enabled: true, Visible: &yes, Children: []contracts.UINode{
				{NodeID: "capture:first", ID: "row", Text: "same", Bounds: []int64{0, 0, 400, 100}, Enabled: true, Visible: &yes, Clickable: true},
			}},
			{NodeID: "capture:section-b", ID: "section-b", Bounds: []int64{0, 400, 400, 800}, Enabled: true, Visible: &yes, Children: []contracts.UINode{
				{NodeID: "capture:second", ID: "row", Text: "same", Bounds: []int64{0, 400, 400, 500}, Enabled: true, Visible: &yes, Clickable: true},
			}},
		}}
	candidates, err := goalCandidates(observation, contracts.GoalRequest{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var candidate goalCandidate
	for _, current := range candidates {
		if current.Operation == "tap" && object(current.Selector, "ancestor")["id"] == "section-a" {
			candidate = current
			break
		}
	}
	if !candidate.Portable || candidate.Selector["kind"] != "descendant" || uiselect.ValidatePortable(candidate.Selector) != nil {
		t.Fatal("unique relationship was discarded or replaced by a capture handle", candidates)
	}
	// Candidates own their portable expression, independently of later captures.
	observation.Tree[0].ID = "changed"
	if object(candidate.Selector, "ancestor")["id"] != "section-a" {
		t.Fatal("candidate retained mutable capture state", candidate)
	}
	observation.Tree[0].ID = "section-a"
	observation.Tree[0].NodeID, observation.Tree[0].Children[0].NodeID = "next:section-a", "next:first"
	observation.Tree[1].NodeID, observation.Tree[1].Children[0].NodeID = "next:section-b", "next:second"
	resolved, err := uiselect.Resolve(observation, candidate.Selector)
	if err != nil || !resolved.Complete || len(resolved.Nodes) != 1 || resolved.Nodes[0].NodeID != "next:first" {
		t.Fatal("portable relationship changed target when capture identities changed", candidate, resolved, err)
	}
	source, err := compileGoalTypeScript(contracts.GoalSpec{Goal: "Open the row in section A"}, contracts.GoalResult{Status: "explored", Steps: []contracts.GoalTraceStep{{Operation: "tap", Params: map[string]any{"selector": candidate.Selector}, Portable: true}}}, "")
	if err != nil || strings.Contains(source, "nodeId") || !strings.Contains(source, `"kind":"descendant"`) || !strings.Contains(source, `"id":"section-a"`) {
		t.Fatal("compiler lost the validated relationship", source, err)
	}
	o, workspace, _ := liveAgentAttempt(t)
	definition := collectGoalTestSource(t, o, workspace.WorkspaceID, source)
	if err := workersup.ValidateQualification(definition); err == nil || err.Error() != "QUALIFICATION_CHECK_REQUIRED" {
		t.Fatal("action-only relationship acquired a business verdict or lost its source-bound proof", err)
	}
}

// Only the next capture's completeness changes; target identity and all known
// selector facts stay equal. Missing facts cannot authorize a portable replay.
type explorationIncompleteProvider struct {
	providers.Provider
	incomplete bool
}

func (p *explorationIncompleteProvider) Observe(ctx context.Context, device contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, device, projection, options)
	if p.incomplete {
		no := false
		observation.TreeComplete = &no
	}
	return observation, err
}

func TestExplorationDraftRejectsIncompleteFreshTarget(t *testing.T) {
	o, base, attempt := scopedAttempt(t, "hierarchical")
	provider := &explorationIncompleteProvider{Provider: base}
	o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{provider})
	ctx := context.Background()
	original, err := o.agentObservation(ctx, "w", attempt, contracts.ObserveTree)
	if err != nil {
		t.Fatal(err)
	}
	provider.incomplete = true
	_, _, err = o.refreshGoalTarget(ctx, "w", attempt, original, "tap", map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "empty"}})
	if err == nil || err.Error() != "MODEL_TARGET_CHANGED" {
		t.Fatal("incomplete fresh capture was promoted into a verified replay target", err)
	}
	if inputs, err := o.Authority.Inputs(ctx, attempt.RunID); err != nil || len(inputs) != 0 || base.inputs.Load() != 0 {
		t.Fatal("unverified fresh target dispatched input", inputs, err)
	}
}
