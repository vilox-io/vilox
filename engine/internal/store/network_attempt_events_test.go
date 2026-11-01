package store

import (
	"encoding/json"
	"fmt"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestNetworkFlowChangesIncrementalScopeAndStableOrder(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	write := func(id, binding string, status int64) {
		t.Helper()
		flow := contracts.Flow{FlowID: id, BindingID: binding, SessionID: "session", DeviceID: "device", Status: status}
		if err := s.Batch(t.Context(), []Doc{{Kind: "flow", ID: id, Workspace: "w", Value: flow}}, "flow.updated", id, nil); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 205; i++ {
		write(fmt.Sprintf("flow-%03d", i), "wanted", 200)
	}
	write("unrelated", "other-binding", 201)
	write("flow-000", "wanted", 202)
	seen := map[string]NetworkFlowChange{}
	var cursor int64
	pages := 0
	for {
		changes, next, more, err := s.NetworkFlowChanges(t.Context(), "w", "wanted", cursor, 100)
		if err != nil || len(changes) > 100 || next < cursor {
			t.Fatal(changes, next, more, err)
		}
		for _, change := range changes {
			var flow contracts.Flow
			if err := json.Unmarshal(change.Body, &flow); err != nil {
				t.Fatal(err)
			}
			if flow.BindingID != "wanted" {
				t.Fatal("cross-binding fact", flow)
			}
			if _, ok := seen[flow.FlowID]; ok {
				t.Fatal("duplicate flow during catch-up", flow.FlowID)
			}
			seen[flow.FlowID] = change
		}
		cursor = next
		pages++
		if !more {
			break
		}
	}
	if len(seen) != 205 || pages != 3 {
		t.Fatal("incomplete bounded catch-up", len(seen), pages)
	}
	initialOrder := seen["flow-000"].Order
	initialStart := seen["flow-000"].StartedSequence
	if initialStart <= 0 || initialStart >= seen["flow-000"].Sequence {
		t.Fatal("updated request lost its first publication", seen["flow-000"])
	}
	var first contracts.Flow
	if err := json.Unmarshal(seen["flow-000"].Body, &first); err != nil || first.Status != 202 {
		t.Fatal("latest event did not collapse", first, err)
	}
	changes, next, more, err := s.NetworkFlowChanges(t.Context(), "w", "wanted", cursor, 100)
	if err != nil || len(changes) != 0 || more || next != cursor {
		t.Fatal("unchanged scope replayed history", changes, next, more, err)
	}
	write("unrelated", "other-binding", 203)
	changes, next, more, err = s.NetworkFlowChanges(t.Context(), "w", "wanted", cursor, 100)
	if err != nil || len(changes) != 0 || more || next <= cursor {
		t.Fatal("unrelated event did not advance cursor", changes, next, more, err)
	}
	cursor = next
	write("flow-000", "wanted", 204)
	changes, next, more, err = s.NetworkFlowChanges(t.Context(), "w", "wanted", cursor, 100)
	if err != nil || len(changes) != 1 || more || next <= cursor || changes[0].Order != initialOrder {
		t.Fatal("late update lost original request order", changes, next, more, err)
	}
	if err := json.Unmarshal(changes[0].Body, &first); err != nil || first.Status != 204 {
		t.Fatal("late update body stale", first, err)
	}
	if changes[0].StartedSequence != initialStart || changes[0].StartedSequence > cursor {
		t.Fatal("late response entered a newer recording window", changes[0], cursor)
	}
}

func TestNetworkFlowFactsKeepRequestAndRuleProvenance(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	flow := contracts.Flow{FlowID: "flow", BindingID: "binding", SessionID: "session", DeviceID: "device", Method: "POST", URL: "https://fixture.invalid/request", Lifecycle: "closed", RequestComplete: true, RuleID: "rule", RuleRevision: "application", RuleSnapshotID: "effective-snapshot", RulesHash: "hash", AppIdentity: "unverified_token", SourceLevel: "L4"}
	if err := s.Put(t.Context(), "flow", flow.FlowID, "w", flow); err != nil {
		t.Fatal(err)
	}
	facts, err := s.ReadNetworkFlowFacts(t.Context(), "w", "binding", contracts.AttemptNetFlowsParams{})
	if err != nil || len(facts.Flows) != 1 {
		t.Fatal(facts, err)
	}
	fact := facts.Flows[0]
	if fact.RuleRevision != flow.RuleRevision || fact.RuleSnapshotID != flow.RuleSnapshotID || fact.RulesHash != flow.RulesHash || fact.RequestComplete != flow.RequestComplete || fact.AppIdentity != flow.AppIdentity || fact.SourceLevel != flow.SourceLevel {
		t.Fatal("projection dropped authoritative provenance", fact)
	}
}
