package orchestrator

import (
	"context"
	"errors"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/flowdecode"
)

func (o *Orchestrator) decodeAttemptFlow(ctx context.Context, principal authz.Principal, workspace string, attempt contracts.Attempt, params map[string]any) (contracts.NetworkFlowDecodeResult, error) {
	var q contracts.AttemptNetDecodeParams
	if err := decodeOperationParams(params, &q); err != nil {
		return contracts.NetworkFlowDecodeResult{}, err
	}
	var flow contracts.Flow
	if _, err := o.Store.GetInWorkspace(ctx, "flow", q.FlowID, workspace, &flow); err != nil {
		return contracts.NetworkFlowDecodeResult{}, err
	}
	if attempt.BindingID == "" || flow.BindingID != attempt.BindingID || flow.DeviceID != attempt.DeviceID {
		return contracts.NetworkFlowDecodeResult{}, errors.New("NETWORK_DECODER_FLOW_SCOPE_MISMATCH")
	}
	var configuration []byte
	if q.ContextAsset != "" {
		var err error
		configuration, err = o.FrozenAsset(ctx, workspace, attempt, q.ContextAsset)
		if err != nil {
			return contracts.NetworkFlowDecodeResult{}, err
		}
	}
	value, release, err := (flowdecode.Service{Store: o.Store, Evidence: o.Evidence}).Decode(ctx, workspace, q.FlowID, q.PluginID, q.PluginVersion, q.DecoderID, principal.ID, configuration)
	if err != nil {
		return value, err
	}
	defer release()
	if err := o.addAttemptEvidence(ctx, workspace, attempt.AttemptID, []string{value.EvidenceID}); err != nil {
		return contracts.NetworkFlowDecodeResult{}, err
	}
	return value, nil
}
