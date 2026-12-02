package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

var ErrMockState = errors.New("NETWORK_MOCK_STATE_UNCONFIRMED")

func (s *Store) mockStateResult(ctx context.Context, err error) error {
	if !errors.Is(err, ErrMockState) && !errors.Is(err, ErrNotFound) {
		return s.writeResult(ctx, err)
	}
	return err
}

func mockGenerationID(ref, generation string) string { return ref + "/" + generation }

func mockOrdinal(value string) (uint64, error) {
	n, err := strconv.ParseUint(value, 10, 63)
	if err != nil || strconv.FormatUint(n, 10) != value {
		return 0, ErrMockState
	}
	return n, nil
}

func (s *Store) mockRead(ctx context.Context, tx *sql.Tx, memory *memoryTxn, kind, id, workspace string, out any) (int64, error) {
	if memoryKind(kind) {
		row, ok := memory.lookup(kind, id)
		if !ok || row.workspace != workspace {
			return 0, ErrNotFound
		}
		return row.revision, contracts.DecodeJSON(row.body, out)
	}
	var raw []byte
	var revision int64
	err := tx.QueryRowContext(ctx, "SELECT body,revision FROM docs WHERE kind=? AND id=? AND workspace=?", kind, id, workspace).Scan(&raw, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err == nil {
		err = contracts.DecodeJSON(raw, out)
	}
	return revision, err
}

func (s *Store) commitMockState(ctx context.Context, tx *sql.Tx, memory *memoryTxn, workspace, event, subject string, docs []Doc) error {
	if _, err := s.writeDocuments(ctx, tx, memory, docs); err != nil {
		return err
	}
	if err := writeEvents(ctx, tx, []EventData{{Workspace: workspace, Kind: event, Subject: subject}}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	memory.commit()
	s.notify()
	return nil
}

// Initialization is part of binding admission, never a missing-row fallback
// during allocation or restart. A shared identity has one immutable program.
func (s *Store) EnsureMockState(ctx context.Context, desired contracts.NetworkMockState) (state contracts.NetworkMockState, result error) {
	defer func() { result = s.mockStateResult(ctx, result) }()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return state, err
	}
	defer tx.Rollback()
	txn := s.beginMemory()
	defer txn.done()
	_, err = s.mockRead(ctx, tx, txn, "network_mock_state", desired.StateRef, desired.WorkspaceID, &state)
	if err == nil {
		if state.StateRef != desired.StateRef || state.WorkspaceID != desired.WorkspaceID || state.Scope != desired.Scope || state.RuleRevision != desired.RuleRevision || state.ProgramHash != desired.ProgramHash || state.StateID != desired.StateID || state.OriginBindingID != desired.OriginBindingID || state.OriginSessionID != desired.OriginSessionID || state.RuleID != desired.RuleID {
			return state, ErrMockState
		}
		var generation contracts.NetworkMockStateGeneration
		if _, err := s.mockRead(ctx, tx, txn, "network_mock_generation", mockGenerationID(state.StateRef, state.HeadGeneration), state.WorkspaceID, &generation); err != nil {
			return state, err
		}
		return state, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return state, err
	}
	state = desired
	state.HeadGeneration, state.CreatedAt = "1", Now()
	generation := contracts.NetworkMockStateGeneration{StateRef: state.StateRef, Generation: "1", Allocated: "0", CreatedAt: state.CreatedAt}
	err = s.commitMockState(ctx, tx, txn, state.WorkspaceID, "network.mock_state_created", state.StateRef, []Doc{
		{Kind: "network_mock_state", ID: state.StateRef, Workspace: state.WorkspaceID, Value: state, CreateOnly: true},
		{Kind: "network_mock_generation", ID: mockGenerationID(state.StateRef, "1"), Workspace: state.WorkspaceID, Value: generation, CreateOnly: true},
	})
	return state, err
}

func (s *Store) MockState(ctx context.Context, workspace, ref, generation string) (contracts.NetworkMockStateView, error) {
	var view contracts.NetworkMockStateView
	if _, err := s.GetInWorkspace(ctx, "network_mock_state", ref, workspace, &view.State); err != nil {
		return view, err
	}
	if generation == "" {
		generation = view.State.HeadGeneration
	}
	if view.State.StateRef != ref || view.State.WorkspaceID != workspace {
		return view, ErrMockState
	}
	_, err := s.GetInWorkspace(ctx, "network_mock_generation", mockGenerationID(ref, generation), workspace, &view.Generation)
	if err == nil && (view.Generation.StateRef != ref || view.Generation.Generation != generation) {
		err = ErrMockState
	}
	return view, err
}

func (s *Store) ResetMockState(ctx context.Context, workspace, ref, expected string) (view contracts.NetworkMockStateView, result error) {
	defer func() { result = s.mockStateResult(ctx, result) }()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return view, err
	}
	defer tx.Rollback()
	txn := s.beginMemory()
	defer txn.done()
	revision, err := s.mockRead(ctx, tx, txn, "network_mock_state", ref, workspace, &view.State)
	if err != nil {
		return view, err
	}
	n, err := mockOrdinal(expected)
	if err != nil || n == 0 || n == math.MaxInt64 || view.State.HeadGeneration != expected || view.State.StateRef != ref || view.State.WorkspaceID != workspace {
		return view, ErrConflict
	}
	var previous contracts.NetworkMockStateGeneration
	if _, err := s.mockRead(ctx, tx, txn, "network_mock_generation", mockGenerationID(ref, expected), workspace, &previous); err != nil {
		return view, err
	}
	if _, err := mockOrdinal(previous.Allocated); err != nil || previous.StateRef != ref || previous.Generation != expected {
		return view, ErrMockState
	}
	view.State.HeadGeneration = strconv.FormatUint(n+1, 10)
	view.Generation = contracts.NetworkMockStateGeneration{StateRef: ref, Generation: view.State.HeadGeneration, Allocated: "0", CreatedAt: Now()}
	err = s.commitMockState(ctx, tx, txn, workspace, "network.mock_state_reset", ref, []Doc{
		{Kind: "network_mock_state", ID: ref, Workspace: workspace, Value: view.State, Expected: &revision},
		{Kind: "network_mock_generation", ID: mockGenerationID(ref, view.Generation.Generation), Workspace: workspace, Value: view.Generation, CreateOnly: true},
	})
	return view, err
}

type MockAllocation struct {
	Workspace, FlowID, BindingID, RuleRevision string
	ApplicationID, SnapshotID                  string
	Pin                                        contracts.NetworkMockStatePin
	Counts                                     []int64
	Exhaustion                                 string
}

// allocateNetworkFlowState runs inside the Flow selection transaction.
// Header-only rules select at creation; body predicates select after the body
// arrives. No counter or decision is visible before the same atomic commit.
func (s *Store) allocateNetworkFlowState(ctx context.Context, tx *sql.Tx, memory *memoryTxn, request MockAllocation) (decision contracts.NetworkMockDecision, err error) {
	// Read only this selected pin; a binding may contain many unrelated rules.
	// Bound Go memory independently of the binding's entire JSON document.
	var state, revision, bindingID string
	var ready, pinned bool
	err = tx.QueryRowContext(ctx, `SELECT json_extract(body,'$.state'),json_extract(body,'$.ruleRevision'),json_extract(body,'$.bindingId'),COALESCE(json_extract(body,'$.ready'),0),
 EXISTS(SELECT 1 FROM json_each(body,'$.mockStates') p WHERE json_extract(p.value,'$.ruleId')=? AND json_extract(p.value,'$.stateRef')=? AND json_extract(p.value,'$.generation')=? AND json_extract(p.value,'$.programHash')=?)
 FROM docs WHERE kind='binding' AND id=? AND workspace=?`, request.Pin.RuleID, request.Pin.StateRef, request.Pin.Generation, request.Pin.ProgramHash, request.BindingID, request.Workspace).Scan(&state, &revision, &bindingID, &ready, &pinned)
	if errors.Is(err, sql.ErrNoRows) {
		return decision, ErrMockState
	}
	if err != nil {
		return decision, err
	}
	if request.ApplicationID != "" {
		err = tx.QueryRowContext(ctx, `SELECT json_extract(a.body,'$.ruleRevision'),
 EXISTS(SELECT 1 FROM json_each(a.body,'$.mockStates') p WHERE json_extract(p.value,'$.ruleId')=? AND json_extract(p.value,'$.stateRef')=? AND json_extract(p.value,'$.generation')=? AND json_extract(p.value,'$.programHash')=?)
 FROM docs a JOIN docs v ON v.kind='network_attempt_rule_snapshot' AND v.id=? AND v.workspace=a.workspace
 WHERE a.kind='network_rule_application' AND a.id=? AND a.workspace=? AND json_extract(a.body,'$.bindingId')=?
 AND json_extract(v.body,'$.bindingId')=? AND EXISTS(SELECT 1 FROM json_each(v.body,'$.applications') WHERE value=a.id)`,
			request.Pin.RuleID, request.Pin.StateRef, request.Pin.Generation, request.Pin.ProgramHash, request.SnapshotID, request.ApplicationID, request.Workspace, request.BindingID, request.BindingID).Scan(&revision, &pinned)
		if errors.Is(err, sql.ErrNoRows) {
			return decision, ErrMockState
		}
		if err != nil {
			return decision, err
		}
	}
	if !pinned || !ready || state != "active" || revision != request.RuleRevision || bindingID != request.BindingID {
		return decision, ErrMockState
	}
	var head contracts.NetworkMockState
	if _, err := s.mockRead(ctx, tx, memory, "network_mock_state", request.Pin.StateRef, request.Workspace, &head); err != nil {
		return decision, err
	}
	if head.StateRef != request.Pin.StateRef || head.RuleRevision != request.RuleRevision || head.ProgramHash != request.Pin.ProgramHash {
		return decision, ErrMockState
	}
	var generation contracts.NetworkMockStateGeneration
	genID := mockGenerationID(head.StateRef, request.Pin.Generation)
	genRevision, err := s.mockRead(ctx, tx, memory, "network_mock_generation", genID, request.Workspace, &generation)
	if err != nil {
		return decision, err
	}
	allocated, err := mockOrdinal(generation.Allocated)
	if err != nil || allocated == math.MaxInt64 || generation.StateRef != head.StateRef || generation.Generation != request.Pin.Generation || len(request.Counts) == 0 || len(request.Counts) > 128 {
		return decision, ErrMockState
	}
	ordinal := allocated + 1
	decision = contracts.NetworkMockDecision{StateRef: head.StateRef, Generation: generation.Generation, Ordinal: strconv.FormatUint(ordinal, 10), ResponseIndex: -1, Outcome: request.Exhaustion, Exhausted: true, ProgramHash: head.ProgramHash, RuleRevision: request.RuleRevision, RuleID: request.Pin.RuleID, BindingID: request.BindingID}
	var limit uint64
	for i, count := range request.Counts {
		if count <= 0 || count > 1_000_000_000 {
			return contracts.NetworkMockDecision{}, ErrMockState
		}
		limit += uint64(count)
		if decision.ResponseIndex < 0 && ordinal <= limit {
			decision.ResponseIndex, decision.Outcome, decision.Exhausted = int64(i), "mock", false
		}
	}
	if decision.Exhausted && request.Exhaustion == "repeatLast" {
		decision.ResponseIndex, decision.Outcome = int64(len(request.Counts)-1), "mock"
	}
	if decision.Outcome != "mock" && decision.Outcome != "passThrough" && decision.Outcome != "failClosed" {
		return contracts.NetworkMockDecision{}, ErrMockState
	}
	if err := contracts.Validate("NetworkMockDecision", decision); err != nil {
		return decision, ErrMockState
	}
	generation.Allocated = decision.Ordinal
	_, err = s.writeDocuments(ctx, tx, memory, []Doc{
		{Kind: "network_mock_generation", ID: genID, Workspace: request.Workspace, Value: generation, Expected: &genRevision},
		{Kind: "network_mock_allocation", ID: request.FlowID, Workspace: request.Workspace, Value: decision, CreateOnly: true},
	})
	if err == nil {
		err = writeEvents(ctx, tx, []EventData{{Workspace: request.Workspace, Kind: "network.mock_state_allocated", Subject: request.FlowID}})
	}
	return decision, err
}
