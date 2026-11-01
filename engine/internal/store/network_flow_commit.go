package store

import (
	"context"
	"database/sql"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

// InitialNetworkFlow is host-owned data, not a transaction callback. Only the
// publisher's initial stage may create it; later stages never reallocate state.
type InitialNetworkFlow struct {
	Flow contracts.Flow
	Mock *MockAllocation
}

func (s *Store) writeInitialNetworkFlow(ctx context.Context, tx *sql.Tx, workspace string, start InitialNetworkFlow) (contracts.Flow, error) {
	flow := start.Flow
	if flow.FlowID == "" || flow.BindingID == "" || flow.SessionID == "" || flow.Lifecycle != "open" || !flow.Incomplete || flow.MockState != nil {
		return contracts.Flow{}, ErrConflict
	}
	if start.Mock != nil {
		request := *start.Mock
		if request.Workspace != workspace || request.FlowID != flow.FlowID || request.BindingID != flow.BindingID || request.RuleRevision != flow.RuleRevision || request.Pin.RuleID != flow.RuleID {
			return contracts.Flow{}, ErrConflict
		}
		decision, err := s.allocateNetworkFlowState(ctx, tx, request)
		if errors.Is(err, ErrMockState) || errors.Is(err, ErrNotFound) {
			return contracts.Flow{}, errors.Join(ErrConflict, ErrMockState)
		}
		if err != nil {
			return contracts.Flow{}, err
		}
		flow.MockState = &decision
	}
	_, err := s.writeDocuments(ctx, tx, []Doc{{Kind: "flow", ID: flow.FlowID, Workspace: workspace, Value: flow, CreateOnly: true}})
	if err == nil {
		err = writeEvents(ctx, tx, []EventData{{Workspace: workspace, Kind: "flow.updated", Subject: flow.FlowID}})
	}
	return flow, err
}

// AssignNetworkFlowState is the one selection commit for a body-matched Flow.
// Headers are already visible while its body arrives; the selected rule and
// sequence ordinal become visible atomically before any response is delivered.
func (s *Store) AssignNetworkFlowState(ctx context.Context, request MockAllocation) (decision contracts.NetworkMockDecision, result error) {
	defer func() {
		result = s.mockStateResult(ctx, result)
	}()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return decision, err
	}
	defer tx.Rollback()
	var flow contracts.Flow
	revision, err := mockRead(ctx, tx, "flow", request.FlowID, request.Workspace, &flow)
	if err != nil {
		return decision, err
	}
	if flow.FlowID != request.FlowID || flow.BindingID != request.BindingID || flow.Lifecycle != "open" || flow.MockState != nil || flow.RuleID != "" ||
		flow.RuleRevision != request.RuleRevision && (request.ApplicationID == "" || request.SnapshotID == "" || flow.RuleSnapshotID != request.SnapshotID) {
		return decision, ErrConflict
	}
	decision, err = s.allocateNetworkFlowState(ctx, tx, request)
	if err != nil {
		return decision, err
	}
	flow.RuleID, flow.RuleRevision, flow.MockState = request.Pin.RuleID, request.RuleRevision, &decision
	if err = contracts.Validate("Flow", flow); err != nil {
		return decision, err
	}
	err = s.commitMockState(ctx, tx, request.Workspace, "flow.updated", flow.FlowID, []Doc{{Kind: "flow", ID: flow.FlowID, Workspace: request.Workspace, Value: flow, Expected: &revision}})
	return decision, err
}
