package netplane

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

type RuleRevision struct {
	Revision    string `json:"revision"`
	WorkspaceID string `json:"workspaceId"`
	Rules       []Rule `json:"rules"`
	RulesHash   string `json:"rulesHash"`
	CreatedAt   string `json:"createdAt"`
}

// Saved rules are workspace assets. A preview receipt or its lifetime has no
// authority over publication; apply validates the saved bytes itself.
func (n *Netplane) SaveRules(ctx context.Context, workspace string, rules []Rule) (RuleRevision, error) {
	var result RuleRevision
	raw, err := json.Marshal(rules)
	if err != nil {
		return result, err
	}
	if len(raw) > contracts.RPCRequestBytes || len(rules) > 1000 {
		return result, errors.New("NETWORK_RULE_BUDGET")
	}
	if err := contracts.DecodeJSON(raw, &rules); err != nil {
		return result, err
	}
	if rules == nil {
		rules = []Rule{}
	}
	if err := ValidateRules(ctx, rules); err != nil {
		return result, err
	}
	var current contracts.Workspace
	version, err := n.DB.GetScoped(ctx, "workspace", workspace, workspace, &current)
	if err != nil {
		return result, err
	}
	result = RuleRevision{Revision: store.ID("rules"), WorkspaceID: workspace, Rules: rules, RulesHash: rulesHash(rules), CreatedAt: store.Now()}
	err = n.DB.Batch(ctx, []store.Doc{
		{Kind: "workspace", ID: workspace, Workspace: workspace, Expected: &version, ReadOnly: true},
		{Kind: "network_rule_revision", ID: result.Revision, Workspace: workspace, Value: result, CreateOnly: true},
	}, "network.rules_saved", result.Revision, nil)
	return result, err
}

func (n *Netplane) ApplyRevision(ctx context.Context, workspace, revision string, sessions []string, expected map[string]string, selections ...contracts.NetworkMockStateSelection) (map[string]any, error) {
	var saved RuleRevision
	if _, err := n.DB.GetScoped(ctx, "network_rule_revision", revision, workspace, &saved); err != nil {
		return nil, err
	}
	if saved.Revision != revision || saved.WorkspaceID != workspace || saved.RulesHash != rulesHash(saved.Rules) {
		return nil, errors.New("NETWORK_RULE_REVISION_MISMATCH")
	}
	var current contracts.Workspace
	version, err := n.DB.GetScoped(ctx, "workspace", workspace, workspace, &current)
	if err != nil {
		return nil, err
	}
	return n.apply(ctx, workspace, sessions, expected, saved, version, selections)
}
