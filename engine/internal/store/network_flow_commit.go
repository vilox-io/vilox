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
