package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/providers"
	uiselect "dev.vilox/engine/internal/selector"
	"dev.vilox/engine/internal/testsupport/device"
	"encoding/json"
	"sync/atomic"
	"testing"
)

// A controlled observation fixture exercises the real Authority/Op/check and
// evidence paths. It is not native-platform acceptance.
type scopedObservationProvider struct {
	*testdevice.Provider
	structure string
	reads     atomic.Int32
	inputs    atomic.Int32
}

func (p *scopedObservationProvider) Observe(ctx context.Context, d contracts.Device, projection contracts.ObservationProjection, options providers.CaptureOptions) (providers.RawObservation, error) {
	observation, err := p.Provider.Observe(ctx, d, projection, options)
	if err != nil {
		return observation, err
	}
	p.reads.Add(1)
	if contracts.ObservationHasTree(projection) {
		observation.TreeStructure = p.structure
		observation.Tree = scopedObservationTree()
	}
	var capture contracts.NativeCaptureEvidence
	if err := contracts.DecodeJSON(observation.Capture, &capture); err != nil {
		return observation, err
	}
	// Materialize both fixture samples independently; neither sample borrows
	// the other's nodes or replaces the peer with the primary result.
	if projection == contracts.ObserveCombined {
		capture.PeerTree = scopedObservationTree()
	}
	observation.Capture, err = json.Marshal(capture)
	return observation, err
}

func (p *scopedObservationProvider) ObserveCandidate(ctx context.Context, d contracts.Device, options providers.CaptureOptions) (contracts.NativeCandidate, error) {
	candidate, err := p.Provider.ObserveCandidate(ctx, d, options)
	if err != nil {
		return candidate, err
	}
	p.reads.Add(1)
	candidate.TreeStructure = p.structure
	candidate.Tree = scopedObservationTree()
	return candidate, nil
}

func scopedObservationTree() []contracts.UINode {
	visible := true
	return []contracts.UINode{
		{NodeID: "empty", ID: "empty", Text: "Empty", Enabled: true, Visible: &visible, Bounds: []int64{10, 10, 200, 80}, Children: []contracts.UINode{}},
		{NodeID: "outside", ID: "outside", Text: "Outside", Enabled: true, Visible: &visible, Bounds: []int64{10, 10, 200, 80}, Children: []contracts.UINode{}},
	}
}

func (p *scopedObservationProvider) Execute(ctx context.Context, d contracts.Device, c contracts.NativeCommand) (contracts.NativeExecutionReply, error) {
	p.inputs.Add(1)
	return p.Provider.Execute(ctx, d, c)
}

func scopedAttempt(t *testing.T, structure string) (*Orchestrator, *scopedObservationProvider, contracts.Attempt) {
	t.Helper()
	o, workspace := boundaryOrchestrator(t)
	o.Net = netplane.New(o.Store, o.Evidence)
	t.Cleanup(func() { o.Net.Close() })
	provider, err := testdevice.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { provider.Close() })
	p := &scopedObservationProvider{Provider: provider, structure: structure}
	o.Authority = authority.New(o.Store, o.Evidence, []providers.Provider{p})
	ctx := context.Background()
	if _, err := o.Authority.List(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := o.Authority.ProbeControls(ctx); err != nil {
		t.Fatal(err)
	}
	hold, err := o.Authority.Acquire(ctx, "w", "fake-device", "r", "run")
	if err != nil {
		t.Fatal(err)
	}
	attempt := contracts.Attempt{AttemptID: "a", RunID: "r", DeviceID: hold.DeviceID, HoldID: hold.HoldID, DefinitionHash: "d", Lifecycle: "running", EvidenceComplete: true,
		Checks: []contracts.CheckResult{{ObligationID: "subject", Required: true, Source: "ui", SourceStrength: "platform-tree", Status: "not_run"}}}
	for _, doc := range []struct {
		kind, id string
		value    any
	}{
		{"run", "r", contracts.Run{RunID: "r", WorkspaceID: "w", Kind: "exploration", DefinitionHash: "d"}},
		{"exploration_definition", "d", ExplorationDefinition{Workspace: workspace}},
		{"attempt", "a", attempt},
	} {
		if err := o.Store.Put(ctx, doc.kind, doc.id, "w", doc.value); err != nil {
			t.Fatal(err)
		}
	}
	return o, p, attempt
}

func TestFlatScopedOperationsCannotBecomeAbsenceOrPass(t *testing.T) {
	for _, operation := range []string{"check.ui", "wait", "artifact.screenshot"} {
		t.Run(operation, func(t *testing.T) {
			o, p, attempt := scopedAttempt(t, "flat")
			params := map[string]any{"selector": map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "empty"}, "locator": map[string]any{"id": "outside"}}}
			if operation == "check.ui" {
				params["matcher"], params["obligationId"] = "visible", "subject"
			}
			if operation == "wait" {
				params["timeoutMs"] = 60000
			}
			principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
			value, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, operation, params)
			if operation == "check.ui" {
				if err != nil {
					t.Fatal(err)
				}
				check := value.(contracts.CheckResult)
				if check.Status != "unverified" || check.Message != "UI_HIERARCHY_UNAVAILABLE" || len(check.EvidenceRefs) != 1 {
					t.Fatal("unknown ancestry became a UI verdict", check)
				}
				for _, ref := range check.EvidenceRefs {
					if _, _, err := evidenceRead(t, o.Evidence, context.Background(), ref, "w"); err != nil {
						t.Fatal("unsupported scope lost its real observation evidence", err)
					}
				}
			} else if err == nil || err.Error() != "UI_HIERARCHY_UNAVAILABLE" {
				t.Fatal("unsupported scope became absence or an invented target", value, err)
			}
			if p.inputs.Load() != 0 || p.reads.Load() != 1 {
				t.Fatal("unsupported relationship caused input or a wait retry", p.inputs.Load(), p.reads.Load())
			}
		})
	}
}

func TestHierarchicalEmptyScopeRejectsOverlappingSiblingWhileGlobalFlatCheckRemainsUsable(t *testing.T) {
	for _, test := range []struct{ structure, want string }{{"hierarchical", "fail"}, {"flat", "pass"}} {
		t.Run(test.structure, func(t *testing.T) {
			o, p, attempt := scopedAttempt(t, test.structure)
			params := map[string]any{"selector": map[string]any{"id": "outside"}, "matcher": "visible", "obligationId": "subject"}
			if test.structure == "hierarchical" {
				params["selector"] = map[string]any{"kind": "descendant", "ancestor": map[string]any{"id": "empty"}, "locator": map[string]any{"id": "outside"}}
			}
			principal := authz.Principal{Kind: "worker", AttemptID: attempt.AttemptID, Scopes: []string{"attempt"}, Workspaces: []string{"w"}}
			value, err := o.Op(context.Background(), principal, "w", attempt.AttemptID, "check.ui", params)
			if err != nil {
				t.Fatal(err)
			}
			check := value.(contracts.CheckResult)
			if check.Status != test.want || len(check.EvidenceRefs) != 1 || p.inputs.Load() != 0 {
				t.Fatal("scope/global identity changed", check, p.inputs.Load())
			}
		})
	}
}

func TestSelectorOperationContractsRejectSeparateScope(t *testing.T) {
	for _, test := range []struct {
		contract string
		params   map[string]any
	}{
		{"AttemptWaitParams", map[string]any{"selector": map[string]any{"id": "outside"}, "timeoutMs": 1000}},
		{"AttemptCheckUIParams", map[string]any{"selector": map[string]any{"id": "outside"}, "matcher": "visible", "obligationId": "subject"}},
		{"AttemptArtifactScreenshotParams", map[string]any{"selector": map[string]any{"id": "outside"}}},
	} {
		t.Run(test.contract, func(t *testing.T) {
			if err := contracts.Validate(test.contract, test.params); err != nil {
				t.Fatal("canonical Selector request was rejected", err)
			}
			test.params["scope"] = []any{map[string]any{"id": "empty"}}
			if err := contracts.Validate(test.contract, test.params); err == nil {
				t.Fatal("separate scope[] request remained part of the contract")
			}
		})
	}
}

func TestResolveCapturedSelectorDoesNotTreatUnknownAsEmpty(t *testing.T) {
	visible := true
	observation := contracts.Observation{TreeStructure: "hierarchical", TreeComplete: &visible, Tree: []contracts.UINode{{NodeID: "actual", ID: "outside", Visible: &visible}}, Projection: "combined"}
	if nodes, err := resolveCapturedSelector(observation, map[string]any{"id": "outside"}); err != nil || len(nodes) != 1 || nodes[0].NodeID != "actual" {
		t.Fatal(nodes, err)
	}
	if nodes, err := resolveCapturedSelector(observation, map[string]any{"role": "button"}); err != uiselect.ErrFactsUnavailable || nodes != nil {
		t.Fatal("unknown native fact became an empty set", nodes, err)
	}
	observation.TreeComplete = nil
	if nodes, err := resolveCapturedSelector(observation, map[string]any{"id": "outside"}); err != uiselect.ErrFactsUnavailable || nodes != nil {
		t.Fatal("partial enumeration became a complete set", nodes, err)
	}
}
