package store

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"testing"
)

func namedInitial(start InitialNetworkFlow, id string) InitialNetworkFlow {
	start.Flow.FlowID = id
	request := *start.Mock
	request.FlowID = id
	start.Mock = &request
	return start
}

func TestInitialFlowGroupSharesStateAndIsolatesQuotaAndOwnerFailure(t *testing.T) {
	s, start := mockAllocationFixture(t)
	ctx := context.Background()
	first := namedInitial(start, "one")
	quota := namedInitial(start, "quota")
	wrong := namedInitial(start, "wrong")
	last := namedInitial(start, "last")
	wrong.Mock.Pin.Generation = "absent"
	body := []byte("quota rejected")
	item := indexedItem("too-large", "w", evidenceObjectHash(body), int64(len(body)))
	limit := int64(0)
	groups := []EvidenceCommit{
		{InitialFlow: &first, Guard: EvidenceGuard{Workspace: "w"}},
		{InitialFlow: &quota, Objects: []EvidenceObject{{Hash: item.Hash, Data: body}}, Docs: []Doc{{Kind: "evidence", ID: item.EvidenceID, Workspace: "w", Value: item}}, Guard: EvidenceGuard{Workspace: "w", QuotaBytes: &limit}},
		{InitialFlow: &wrong, Guard: EvidenceGuard{Workspace: "w"}},
		{InitialFlow: &last, Guard: EvidenceGuard{Workspace: "w"}},
	}
	s.EvidenceState().Gate.Lock()
	results, err := s.CommitEvidenceGroups(ctx, groups)
	s.EvidenceState().Gate.Unlock()
	if err != nil || len(results) != 4 || results[0].Err != nil || !errors.Is(results[1].Err, ErrEvidenceQuota) || !errors.Is(results[2].Err, ErrConflict) || results[3].Err != nil {
		t.Fatal(results, err)
	}
	if results[0].FlowStart.Flow.MockState.Ordinal != "1" || results[3].FlowStart.Flow.MockState.Ordinal != "2" || results[1].FlowStart != nil || results[2].FlowStart != nil {
		t.Fatal("failed savepoint consumed ordinal or returned decision", results)
	}
	view, err := s.MockState(ctx, "w", "state", "1")
	if err != nil || view.Generation.Allocated != "2" {
		t.Fatal(view, err)
	}
	for _, id := range []string{"quota", "wrong"} {
		for _, kind := range []string{"flow", "network_mock_allocation"} {
			var value any
			if _, err = s.Get(ctx, kind, id, &value); !errors.Is(err, ErrNotFound) {
				t.Fatal(kind, id, value, err)
			}
		}
	}
	var value any
	if _, err = s.Get(ctx, "evidence", item.EvidenceID, &value); !errors.Is(err, ErrNotFound) {
		t.Fatal("quota evidence leaked", value, err)
	}
	if s.DispatchError() != nil {
		t.Fatal("per-job rejection quarantined other jobs")
	}
}

func TestInitialFlowSQLFailureRollsBackEarlierJobAndQuarantinesGroup(t *testing.T) {
	s, start := mockAllocationFixture(t)
	ctx := context.Background()
	first := namedInitial(start, "one")
	last := namedInitial(start, "two")
	if _, err := s.DB.Exec(`CREATE TRIGGER fail_second_flow BEFORE INSERT ON events WHEN NEW.kind='flow.updated' AND NEW.subject='two' BEGIN SELECT RAISE(ABORT,'injected group failure'); END`); err != nil {
		t.Fatal(err)
	}
	s.EvidenceState().Gate.Lock()
	results, err := s.CommitEvidenceGroups(ctx, []EvidenceCommit{{InitialFlow: &first, Guard: EvidenceGuard{Workspace: "w"}}, {InitialFlow: &last, Guard: EvidenceGuard{Workspace: "w"}}})
	s.EvidenceState().Gate.Unlock()
	if err == nil || results != nil {
		t.Fatal("failed commit exposed original decisions", results, err)
	}
	view, err := s.MockState(ctx, "w", "state", "1")
	if err != nil || view.Generation.Allocated != "0" {
		t.Fatal(view, err)
	}
	for _, id := range []string{"one", "two"} {
		for _, kind := range []string{"flow", "network_mock_allocation"} {
			var value any
			if _, err = s.Get(ctx, kind, id, &value); !errors.Is(err, ErrNotFound) {
				t.Fatal(kind, id, value, err)
			}
		}
	}
	if s.DispatchError() == nil {
		t.Fatal("storage failure did not quarantine")
	}
}

func TestInitialFlowDuplicateNeverReopensOriginalTerminalFlow(t *testing.T) {
	s, start := mockAllocationFixture(t)
	result, err := commitInitialFixture(s, start)
	if err != nil {
		t.Fatal(err)
	}
	original := result.FlowStart.Flow
	original.Lifecycle = "closed"
	original.Status = 201
	if err = s.Put(context.Background(), "flow", original.FlowID, "w", original); err != nil {
		t.Fatal(err)
	}
	if _, err = commitInitialFixture(s, start); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	var stored contracts.Flow
	if _, err = s.Get(context.Background(), "flow", original.FlowID, &stored); err != nil || stored.Lifecycle != "closed" || stored.Status != 201 || *stored.MockState != *original.MockState {
		t.Fatal(stored, err)
	}
}
