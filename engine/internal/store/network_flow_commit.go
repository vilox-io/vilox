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

func (s *Store) writeInitialNetworkFlow(ctx context.Context, tx *sql.Tx, workspace string, start InitialNetworkFlow) (NetworkFlowStartReceipt, error) {
	flow := start.Flow
	if flow.FlowID == "" || flow.BindingID == "" || flow.SessionID == "" || flow.Lifecycle != "open" || !flow.Incomplete || flow.MockState != nil {
		return NetworkFlowStartReceipt{}, ErrConflict
	}
	docs := []Doc{{Kind: "flow", ID: flow.FlowID, Workspace: workspace, CreateOnly: true}}
	if source := start.Source; source != nil {
		if a := source.Admission; a != nil {
			if a.Protocol == "http2" {
				if a.HeadersReadTicket == 0 || a.HeadersStartOffset < 24 || len(a.RequestSHA256) != 64 {
					return NetworkFlowStartReceipt{}, ErrConflict
				}
			} else if a.Protocol != "" || a.RequestSHA256 != "" || a.HeadersReadTicket != 0 || a.HeadersStartOffset != 0 || source.HTTP2OriginEvidenceRef != "" {
				return NetworkFlowStartReceipt{}, ErrConflict
			}
		}

		if admission := source.Admission; admission != nil &&
			(admission.FlowID != flow.FlowID || admission.DomainID == "" || admission.Ordinal == 0) {
			return NetworkFlowStartReceipt{}, ErrConflict
		}
		if source.WorkspaceID != workspace || source.FlowID != flow.FlowID || source.BindingID != flow.BindingID ||
			source.SessionID != flow.SessionID || source.DeviceID != flow.DeviceID || source.RulesGeneration != flow.Generation ||
			!validNetworkSourceOwner(source.WorkspaceID, source.BindingID, source.SessionID, source.DeviceID, source.RulesGeneration, source.OwnerScope, source.OwnerID, source.AttemptID, source.SourceID, source.SourceBindingID, source.SourceRulesGeneration, source.GrantHash) ||
			!source.SourceKind.valid() {
			return NetworkFlowStartReceipt{}, ErrConflict
		}
		var binding contracts.Binding
		if _, err := mockRead(ctx, tx, "binding", source.BindingID, workspace, &binding); err != nil {
			return NetworkFlowStartReceipt{}, err
		}
		if binding.BindingID != source.BindingID || binding.SessionID != source.SessionID || binding.DeviceID != source.DeviceID ||
			binding.Revision != source.RulesGeneration || binding.OwnerScope != source.OwnerScope || binding.OwnerID != source.OwnerID || binding.AttemptID != source.AttemptID {
			return NetworkFlowStartReceipt{}, ErrConflict
		}
		var association NetworkBindingSource
		if _, err := mockRead(ctx, tx, "network_binding_source", NetworkBindingSourceID(workspace, source.BindingID, source.SourceID), workspace, &association); err != nil {
			return NetworkFlowStartReceipt{}, err
		}
		expected := NetworkBindingSource{
			WorkspaceID: source.WorkspaceID, BindingID: source.BindingID, SessionID: source.SessionID, DeviceID: source.DeviceID,
			RulesGeneration: source.RulesGeneration, OwnerScope: source.OwnerScope, OwnerID: source.OwnerID, AttemptID: source.AttemptID,
			SourceID: source.SourceID, SourceBindingID: source.SourceBindingID, SourceRulesGeneration: source.SourceRulesGeneration,
			SourceGeneration: source.SourceGeneration, GrantHash: source.GrantHash, SourceKind: source.SourceKind, CaptureID: source.CaptureID,
			TunnelID: source.TunnelID, NativeConnectionID: source.NativeConnectionID, State: "active",
		}
		if association != expected {
			return NetworkFlowStartReceipt{}, ErrConflict
		}
		docs = append(docs, Doc{Kind: "network_flow_source", ID: flow.FlowID, Workspace: workspace, Value: *source, CreateOnly: true})
	}
	if start.Mock != nil {
		request := *start.Mock
		if request.Workspace != workspace || request.FlowID != flow.FlowID || request.BindingID != flow.BindingID || request.RuleRevision != flow.RuleRevision || request.Pin.RuleID != flow.RuleID {
			return NetworkFlowStartReceipt{}, ErrConflict
		}
		decision, err := s.allocateNetworkFlowState(ctx, tx, request)
		if errors.Is(err, ErrMockState) || errors.Is(err, ErrNotFound) {
			return NetworkFlowStartReceipt{}, errors.Join(ErrConflict, ErrMockState)
		}
		if err != nil {
			return NetworkFlowStartReceipt{}, err
		}
		flow.MockState = &decision
	}
	docs[0].Value = flow
	if _, err := s.writeDocuments(ctx, tx, docs); err != nil {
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
