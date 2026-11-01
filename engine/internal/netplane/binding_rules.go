package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
)

// BindingRules copies the immutable program actually used by this binding.
// Current editable session rules are not a source for recorded test assets.
func (n *Netplane) BindingRules(ctx context.Context, workspace, id string) ([]Rule, error) {
	var binding contracts.Binding
	if _, err := n.DB.GetInWorkspace(ctx, "binding", id, workspace, &binding); err != nil {
		return nil, err
	}
	var revision RuleRevision
	if _, err := n.DB.GetInWorkspace(ctx, "network_rule_revision", binding.RuleRevision, workspace, &revision); err != nil {
		return nil, err
	}
	if revision.Revision != binding.RuleRevision || revision.WorkspaceID != workspace || contracts.NetworkBindingScopeHash(revision.RulesHash, binding.Environment) != binding.ScopeHash || rulesHash(revision.Rules) != revision.RulesHash {
		return nil, errors.New("NETWORK_RULE_REVISION_MISMATCH")
	}
	return revision.Rules, nil
}
