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
	Flow   contracts.Flow
	Mock   *MockAllocation
	Source *NetworkFlowSource
}

// NetworkFlowStartReceipt identifies the original Flow publication. It becomes
// available to the publisher only after the containing transaction commits.
type NetworkFlowStartReceipt struct {
	Flow                contracts.Flow
	FirstPublicationSeq int64
}

// NetworkRequestAdmission is the original protocol owner's handoff identity.
// The selected binding is carried by NetworkFlowSource, not guessed at admission.
type NetworkRequestAdmission struct {
	RequestSHA256      string `json:"requestSha256"`
	Protocol           string `json:"protocol"`
	HeadersStartOffset int64  `json:"headersStartOffset"`
	HeadersReadTicket  uint64 `json:"headersReadTicket"`
	FlowID             string `json:"flowId"`
	DomainID           string `json:"domainId"`
	Ordinal            uint64 `json:"ordinal"`
}

func (s *Store) writeInitialNetworkFlow(ctx context.Context, tx *sql.Tx, closures *closureTxn, workspace string, start InitialNetworkFlow) (NetworkFlowStartReceipt, error) {
	flow := start.Flow
	if flow.FlowID == "" || flow.BindingID == "" || flow.SessionID == "" || flow.Lifecycle != "open" || !flow.Incomplete || flow.MockState != nil {
		return NetworkFlowStartReceipt{}, ErrConflict
	}
	docs := []Doc{{Kind: "flow", ID: flow.FlowID, Workspace: workspace, CreateOnly: true}}
	if source := start.Source; source != nil {
		if source.WorkspaceID != workspace || source.FlowID != flow.FlowID || source.BindingID != flow.BindingID || !source.SourceKind.valid() {
			return NetworkFlowStartReceipt{}, ErrConflict
		}
		docs = append(docs, Doc{Kind: "network_flow_source", ID: flow.FlowID, Workspace: workspace, Value: *source, CreateOnly: true})
	}
	if start.Mock != nil {
		request := *start.Mock
		if request.Workspace != workspace || request.FlowID != flow.FlowID || request.BindingID != flow.BindingID || request.RuleRevision != flow.RuleRevision || request.Pin.RuleID != flow.RuleID {
			return NetworkFlowStartReceipt{}, ErrConflict
		}
		decision, err := s.allocateNetworkFlowState(ctx, tx, closures, request)
		if errors.Is(err, ErrMockState) || errors.Is(err, ErrNotFound) {
			return NetworkFlowStartReceipt{}, errors.Join(ErrConflict, ErrMockState)
		}
		if err != nil {
			return NetworkFlowStartReceipt{}, err
		}
		flow.MockState = &decision
	}
	docs[0].Value = flow
	if _, err := s.writeDocuments(ctx, tx, closures, docs); err != nil {
		return NetworkFlowStartReceipt{}, err
	}
	event, err := tx.ExecContext(ctx, "INSERT INTO events(workspace,kind,subject,body,at) VALUES(?,?,?,?,?)", workspace, "flow.updated", flow.FlowID, []byte("{}"), Now())
	if err != nil {
		return NetworkFlowStartReceipt{}, err
	}
	seq, err := event.LastInsertId()
	if err != nil {
		return NetworkFlowStartReceipt{}, err
	}
	return NetworkFlowStartReceipt{Flow: flow, FirstPublicationSeq: seq}, nil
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
	txn := s.beginClosures()
	defer txn.done()
	var flow contracts.Flow
	revision, err := mockRead(ctx, tx, "flow", request.FlowID, request.Workspace, &flow)
	if err != nil {
		return decision, err
	}
	if flow.FlowID != request.FlowID || flow.BindingID != request.BindingID || flow.Lifecycle != "open" || flow.MockState != nil || flow.RuleID != "" ||
		flow.RuleRevision != request.RuleRevision && (request.ApplicationID == "" || request.SnapshotID == "" || flow.RuleSnapshotID != request.SnapshotID) {
		return decision, ErrConflict
	}
	decision, err = s.allocateNetworkFlowState(ctx, tx, txn, request)
	if err != nil {
		return decision, err
	}
	flow.RuleID, flow.RuleRevision, flow.MockState = request.Pin.RuleID, request.RuleRevision, &decision
	if err = contracts.Validate("Flow", flow); err != nil {
		return decision, err
	}
	err = s.commitMockState(ctx, tx, txn, request.Workspace, "flow.updated", flow.FlowID, []Doc{{Kind: "flow", ID: flow.FlowID, Workspace: request.Workspace, Value: flow, Expected: &revision}})
	return decision, err
}
