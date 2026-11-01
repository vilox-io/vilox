package orchestrator

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
)

// The sealed report owns the exact binding receipt, including its environment.
// Export must never resolve this receipt through a later mutable binding head.
func (o *Orchestrator) reportBindingSnapshots(ctx context.Context, run contracts.Run, attempts []contracts.Attempt) ([]contracts.NetworkBindingSnapshot, error) {
	snapshots := []contracts.NetworkBindingSnapshot{}
	_, _, err := o.Store.Snapshot(ctx, func(read context.Context) (any, error) {
		seen := map[string]bool{}
		for _, attempt := range attempts {
			if attempt.BindingID == "" {
				continue
			}
			if seen[attempt.BindingID] {
				return nil, errors.New("REPORT_NETWORK_BINDING_OWNER_MISMATCH")
			}
			seen[attempt.BindingID] = true
			var original json.RawMessage
			if _, err := o.Store.GetInWorkspace(read, "binding", attempt.BindingID, run.WorkspaceID, &original); err != nil {
				return nil, err
			}
			var binding contracts.Binding
			if contracts.Validate("Binding", original) != nil || contracts.DecodeJSON(original, &binding) != nil || binding.BindingID != attempt.BindingID || binding.OwnerScope != "run" || binding.OwnerID != run.RunID || binding.AttemptID != attempt.AttemptID || binding.RuleRevision == "" {
				return nil, errors.New("REPORT_NETWORK_BINDING_OWNER_MISMATCH")
			}
			if binding.Environment != nil {
				if err := netplane.ValidateNetworkEnvironment(*binding.Environment); err != nil {
					return nil, err
				}
			}
			var revision netplane.RuleRevision
			if _, err := o.Store.GetInWorkspace(read, "network_rule_revision", binding.RuleRevision, run.WorkspaceID, &revision); err != nil {
				return nil, err
			}
			rules, err := json.Marshal(revision.Rules)
			if err != nil || revision.Revision != binding.RuleRevision || revision.WorkspaceID != run.WorkspaceID || digest.Hash(rules) != revision.RulesHash || contracts.NetworkBindingScopeHash(revision.RulesHash, binding.Environment) != binding.ScopeHash {
				return nil, errors.New("REPORT_NETWORK_BINDING_SCOPE_MISMATCH")
			}
			snapshots = append(snapshots, contracts.NetworkBindingSnapshot{BindingID: binding.BindingID, AttemptID: binding.AttemptID, Sha256: digest.Hash(original), BodyBase64: base64.StdEncoding.EncodeToString(original)})
		}
		return nil, nil
	})
	return snapshots, err
}

func (o *Orchestrator) reportRuleSnapshots(ctx context.Context, run contracts.Run, attempts []contracts.Attempt) ([]contracts.NetworkRuleSnapshot, error) {
	bindings := []string{}
	owners := map[string]string{}
	for _, attempt := range attempts {
		if attempt.BindingID != "" {
			bindings = append(bindings, attempt.BindingID)
			owners[attempt.BindingID] = attempt.AttemptID
		}
	}
	if len(bindings) == 0 {
		return []contracts.NetworkRuleSnapshot{}, nil
	}
	if o.Net == nil {
		return nil, errors.New("REPORT_NETWORK_SOURCE_UNAVAILABLE")
	}
	snapshots, err := o.Net.FreezeAttemptRuleSnapshots(ctx, run.WorkspaceID, bindings)
	if err != nil {
		return nil, err
	}
	for _, snapshot := range snapshots {
		var binding contracts.Binding
		if _, err := o.Store.GetInWorkspace(ctx, "binding", snapshot.BindingID, run.WorkspaceID, &binding); err != nil {
			return nil, err
		}
		if owners[snapshot.BindingID] != snapshot.AttemptID || binding.OwnerID != run.RunID {
			return nil, errors.New("REPORT_NETWORK_SNAPSHOT_OWNER_MISMATCH")
		}
	}
	return snapshots, nil
}
