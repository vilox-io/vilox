package store

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"reflect"
	"testing"
)

func mockAllocationFixture(t *testing.T) (*Store, InitialNetworkFlow) {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	head, err := s.EnsureMockState(ctx, contracts.NetworkMockState{StateRef: "state", WorkspaceID: "w", Scope: "binding", RuleRevision: "rules", ProgramHash: "program", OriginBindingID: "binding", OriginSessionID: "session", RuleID: "rule"})
	if err != nil {
		t.Fatal(err)
	}
	pin := contracts.NetworkMockStatePin{RuleID: "rule", StateRef: head.StateRef, Generation: head.HeadGeneration, ProgramHash: head.ProgramHash}
	request := MockAllocation{Workspace: "w", FlowID: "flow", BindingID: "binding", RuleRevision: "rules", Pin: pin, Counts: []int64{1, 1}, Exhaustion: "failClosed"}
	err = s.Put(ctx, "binding", "binding", "w", contracts.Binding{BindingID: "binding", State: "active", Ready: true, RuleRevision: "rules", MockStates: []contracts.NetworkMockStatePin{pin}})
	if err != nil {
		t.Fatal(err)
	}
	return s, InitialNetworkFlow{Flow: contracts.Flow{FlowID: "flow", BindingID: "binding", SessionID: "session", RuleRevision: "rules", RuleID: "rule", Lifecycle: "open", Incomplete: true}, Mock: &request}
}

func commitInitialFixture(s *Store, start InitialNetworkFlow) (EvidenceCommitResult, error) {
	s.EvidenceState().Gate.Lock()
	defer s.EvidenceState().Gate.Unlock()
	results, err := s.CommitEvidenceGroups(context.Background(), []EvidenceCommit{{InitialFlow: &start, Guard: EvidenceGuard{Workspace: "w"}}})
	if err != nil {
		return EvidenceCommitResult{}, err
	}
	return results[0], results[0].Err
}

func TestMockAllocationReadbackIsImmutableAndRepeatedInitialFlowRejects(t *testing.T) {
	s, start := mockAllocationFixture(t)
	ctx := context.Background()
	first, err := commitInitialFixture(s, start)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := commitInitialFixture(s, start)
	if !errors.Is(err, ErrConflict) || repeated.FlowStart != nil {
		t.Fatal("duplicate initial publication accepted", repeated, err)
	}
	var original contracts.NetworkMockDecision
	if _, err = s.Get(ctx, "network_mock_allocation", "flow", &original); err != nil || !reflect.DeepEqual(&original, first.FlowStart.Flow.MockState) {
		t.Fatal(original, err)
	}
	view, err := s.MockState(ctx, "w", "state", "1")
	if err != nil || view.Generation.Allocated != "1" {
		t.Fatal(view, err)
	}
	var flow contracts.Flow
	if _, err = s.Get(ctx, "flow", "flow", &flow); err != nil || !reflect.DeepEqual(flow.MockState, &original) {
		t.Fatal(flow, err)
	}
	if err = s.DispatchError(); err != nil {
		t.Fatal("identity rejection poisoned storage", err)
	}
}

func TestMockAllocationRollsBackCounterDecisionAndOriginalFlowTogether(t *testing.T) {
	for _, kind := range []string{"network_mock_generation", "network_mock_allocation", "flow"} {
		t.Run(kind, func(t *testing.T) {
			s, start := mockAllocationFixture(t)
			ctx := context.Background()
			operation := "INSERT"
			if kind == "network_mock_generation" {
				operation = "UPDATE"
			}
			if _, err := s.DB.Exec("CREATE TRIGGER fail_mock_write BEFORE " + operation + " ON docs WHEN NEW.kind='" + kind + "' BEGIN SELECT RAISE(ABORT,'mock write failure'); END"); err != nil {
				t.Fatal(err)
			}
			if _, err := commitInitialFixture(s, start); err == nil {
				t.Fatal("failure accepted")
			}
			view, err := s.MockState(ctx, "w", "state", "1")
			if err != nil || view.Generation.Allocated != "0" {
				t.Fatal(view, err)
			}
			for _, kind := range []string{"flow", "network_mock_allocation"} {
				var value any
				if _, err = s.Get(ctx, kind, "flow", &value); !errors.Is(err, ErrNotFound) {
					t.Fatal(kind, value, err)
				}
			}
			if s.DispatchError() == nil {
				t.Fatal("actual writer failure did not close dispatch")
			}
		})
	}
}
