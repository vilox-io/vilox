package netplane

import (
	"context"
	"errors"
	"reflect"
	"sort"

	"dev.vilox/engine/internal/contracts"
)

// FreezeAttemptRuleSnapshots exports actual immutable effective versions. It
// never synthesizes an initial version or follows the current runtime head.
func (n *Netplane) FreezeAttemptRuleSnapshots(ctx context.Context, workspace string, bindings []string) ([]contracts.NetworkRuleSnapshot, error) {
	type ordered struct {
		sequence int64
		snapshot contracts.NetworkRuleSnapshot
	}
	versions := []ordered{}
	_, _, err := n.DB.Snapshot(ctx, func(read context.Context) (any, error) {
		seen := map[string]bool{}
		for _, id := range bindings {
			if seen[id] {
				continue
			}
			seen[id] = true
			records, err := n.DB.NetworkRuleSnapshotRecords(read, workspace, id)
			if err != nil {
				return nil, err
			}
			if len(records) == 0 {
				continue
			}
			var binding contracts.Binding
			if _, err := n.DB.GetInWorkspace(read, "binding", id, workspace, &binding); err != nil {
				return nil, err
			}
			if binding.BindingID != id || binding.OwnerScope != "run" || binding.AttemptID == "" {
				return nil, errors.New("NETWORK_RULE_SNAPSHOT_IDENTITY_INVALID")
			}
			for _, record := range records {
				var snapshot, published contracts.NetworkRuleSnapshot
				if contracts.DecodeJSON(record.Body, &snapshot) != nil || contracts.Validate("NetworkRuleSnapshot", snapshot) != nil || contracts.DecodeJSON(record.Publication, &published) != nil || !reflect.DeepEqual(snapshot, published) || snapshot.Version != record.Version || snapshot.BindingID != id || snapshot.AttemptID != binding.AttemptID || snapshot.BaseRevision != binding.RuleRevision || record.AttemptID != snapshot.AttemptID {
					return nil, errors.New("NETWORK_RULE_SNAPSHOT_IDENTITY_INVALID")
				}
				var rules []Rule
				applications := map[string]bool{}
				for _, applicationID := range snapshot.Applications {
					if applications[applicationID] {
						return nil, errors.New("NETWORK_RULE_SNAPSHOT_IDENTITY_INVALID")
					}
					applications[applicationID] = true
					var application attemptRuleApplication
					if _, err := n.DB.GetInWorkspace(read, "network_rule_application", applicationID, workspace, &application); err != nil {
						return nil, err
					}
					if application.MockID != applicationID || application.BindingID != id || application.AttemptID != snapshot.AttemptID {
						return nil, errors.New("NETWORK_RULE_SNAPSHOT_IDENTITY_INVALID")
					}
					var revision RuleRevision
					if _, err := n.DB.GetInWorkspace(read, "network_rule_revision", application.RuleRevision, workspace, &revision); err != nil {
						return nil, err
					}
					if revision.Revision != application.RuleRevision || revision.WorkspaceID != workspace || revision.RulesHash != application.RulesHash || rulesHash(revision.Rules) != revision.RulesHash {
						return nil, errors.New("NETWORK_RULE_REVISION_MISMATCH")
					}
					rules = append(rules, revision.Rules...)
				}
				var base RuleRevision
				if _, err := n.DB.GetInWorkspace(read, "network_rule_revision", snapshot.BaseRevision, workspace, &base); err != nil {
					return nil, err
				}
				if base.Revision != snapshot.BaseRevision || base.WorkspaceID != workspace || contracts.NetworkBindingScopeHash(base.RulesHash, binding.Environment) != binding.ScopeHash || rulesHash(base.Rules) != base.RulesHash {
					return nil, errors.New("NETWORK_RULE_REVISION_MISMATCH")
				}
				rules = append(rules, base.Rules...)
				if rulesHash(rules) != snapshot.RulesHash {
					return nil, errors.New("NETWORK_RULE_SNAPSHOT_HASH_MISMATCH")
				}
				versions = append(versions, ordered{record.Sequence, snapshot})
			}
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i].sequence < versions[j].sequence })
	result := make([]contracts.NetworkRuleSnapshot, 0, len(versions))
	for _, version := range versions {
		result = append(result, version.snapshot)
	}
	return result, nil
}
