package orchestrator

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

// Read facts come from the attempt's actual binding. Business code may derive
// value assertions from them, but cannot relabel those as independent oracles.
func (o *Orchestrator) networkFacts(ctx context.Context, workspace string, a contracts.Attempt, operation string, params map[string]any) (any, error) {
	if a.BindingID == "" {
		return nil, errors.New("NETWORK_BINDING_REQUIRED")
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	var result any
	var refs []string
	if operation == "net.flows" {
		var q contracts.AttemptNetFlowsParams
		if err = contracts.DecodeJSON(encoded, &q); err != nil {
			return nil, err
		}
		result, err = o.Net.AttemptFlows(ctx, workspace, a.BindingID, q)
	} else {
		var q contracts.AttemptNetFieldsParams
		if err = contracts.DecodeJSON(encoded, &q); err != nil {
			return nil, err
		}
		facts, e := o.Net.AttemptFields(ctx, workspace, a.BindingID, q)
		result, err, refs = facts, e, facts.EvidenceRefs
	}
	if err != nil {
		return nil, err
	}
	name := "NetworkFieldFacts"
	if operation == "net.flows" {
		name = "NetworkFlowFacts"
	}
	if err = contracts.Validate(name, result); err != nil {
		return nil, err
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	item, release, err := o.Evidence.PutPinned(ctx, workspace, "network_facts", data)
	if err != nil {
		return nil, err
	}
	defer release()
	refs = append(refs, item.EvidenceID)
	if err = o.addAttemptEvidence(ctx, workspace, a.AttemptID, refs); err != nil {
		return nil, err
	}
	return map[string]any{"evidenceId": item.EvidenceID, "facts": result}, nil
}
