package evidence

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
)

func archivedRuleSnapshots(report any) ([]contracts.NetworkRuleSnapshot, error) {
	envelope, ok := report.(map[string]any)
	if !ok {
		return nil, errors.New("REPORT_NETWORK_MANIFEST_INVALID")
	}
	if encoded, ok := envelope["sealedPayloadBase64"].(string); ok {
		body, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || contracts.DecodeJSON(body, &envelope) != nil {
			return nil, errors.New("REPORT_NETWORK_MANIFEST_INVALID")
		}
	}
	value, present := envelope["networkRuleSnapshots"]
	if !present {
		return []contracts.NetworkRuleSnapshot{}, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var snapshots []contracts.NetworkRuleSnapshot
	if contracts.DecodeJSON(raw, &snapshots) != nil || snapshots == nil {
		return nil, errors.New("REPORT_NETWORK_MANIFEST_INVALID")
	}
	seen := map[string]bool{}
	for _, snapshot := range snapshots {
		if contracts.Validate("NetworkRuleSnapshot", snapshot) != nil || !archiveRuleID.MatchString(snapshot.Version) || seen[snapshot.Version] {
			return nil, errors.New("REPORT_NETWORK_SNAPSHOT_INVALID")
		}
		seen[snapshot.Version] = true
	}
	return snapshots, nil
}

type archivedDynamicApplication struct {
	MockID       string `json:"mockId"`
	BindingID    string `json:"bindingId"`
	AttemptID    string `json:"attemptId"`
	RuleRevision string `json:"ruleRevision"`
	RulesHash    string `json:"rulesHash"`
}

type archivedDynamicRevision struct {
	Revision    string                  `json:"revision"`
	WorkspaceID string                  `json:"workspaceId"`
	RulesHash   string                  `json:"rulesHash"`
	Rules       []contracts.NetworkRule `json:"rules"`
}

func (s *Store) archivedDynamicRules(ctx context.Context, workspace, id string, refs archiveRules) (archivedDynamicRevision, error) {
	var revision archivedDynamicRevision
	if !refs[id] {
		return revision, errors.New("REPORT_NETWORK_RULE_REFERENCE_INVALID")
	}
	if _, err := s.DB.GetInWorkspace(ctx, "network_rule_revision", id, workspace, &revision); err != nil {
		return revision, err
	}
	raw, err := json.Marshal(revision.Rules)
	if err != nil || revision.Revision != id || revision.WorkspaceID != workspace || contentHash(raw) != revision.RulesHash {
		return revision, errors.New("REPORT_NETWORK_RULE_IDENTITY_INVALID")
	}
	return revision, nil
}

// exportReport has already verified the sealed payload digest. Only its
// immutable version IDs select assets here; current rule heads are irrelevant.
// Exact source bytes are written into the archive and hashed by its manifest.
func (s *Store) writeArchiveRuleSnapshots(ctx context.Context, workspace, runID string, report any, refs archiveRules, write func(string, []byte) error) error {
	snapshots, err := archivedRuleSnapshots(report)
	if err != nil {
		return err
	}
	applications := map[string]bool{}
	for _, snapshot := range snapshots {
		var original json.RawMessage
		if _, err := s.DB.GetInWorkspace(ctx, "network_attempt_rule_snapshot", snapshot.Version, workspace, &original); err != nil {
			return err
		}
		var stored contracts.NetworkRuleSnapshot
		if contracts.DecodeJSON(original, &stored) != nil || !reflect.DeepEqual(stored, snapshot) {
			return errors.New("REPORT_NETWORK_SNAPSHOT_CHANGED")
		}
		var binding contracts.Binding
		if _, err := s.DB.GetInWorkspace(ctx, "binding", snapshot.BindingID, workspace, &binding); err != nil {
			return err
		}
		if binding.BindingID != snapshot.BindingID || binding.OwnerScope != "run" || binding.OwnerID != runID || binding.AttemptID != snapshot.AttemptID || binding.RuleRevision != snapshot.BaseRevision {
			return errors.New("REPORT_NETWORK_SNAPSHOT_IDENTITY_INVALID")
		}
		var rules []contracts.NetworkRule
		seen := map[string]bool{}
		for _, id := range snapshot.Applications {
			if !archiveRuleID.MatchString(id) || seen[id] {
				return errors.New("REPORT_NETWORK_RULE_REFERENCE_INVALID")
			}
			seen[id] = true
			var raw json.RawMessage
			if _, err := s.DB.GetInWorkspace(ctx, "network_rule_application", id, workspace, &raw); err != nil {
				return err
			}
			var application archivedDynamicApplication
			if contracts.DecodeJSON(raw, &application) != nil || application.MockID != id || application.BindingID != snapshot.BindingID || application.AttemptID != snapshot.AttemptID {
				return errors.New("REPORT_NETWORK_SNAPSHOT_IDENTITY_INVALID")
			}
			revision, err := s.archivedDynamicRules(ctx, workspace, application.RuleRevision, refs)
			if err != nil {
				return err
			}
			if revision.RulesHash != application.RulesHash {
				return errors.New("REPORT_NETWORK_RULE_IDENTITY_INVALID")
			}
			rules = append(rules, revision.Rules...)
			if !applications[id] {
				if err := write("network/applications/"+id+".json", raw); err != nil {
					return err
				}
				applications[id] = true
			}
		}
		base, err := s.archivedDynamicRules(ctx, workspace, snapshot.BaseRevision, refs)
		if err != nil {
			return err
		}
		if base.RulesHash != binding.ScopeHash {
			return errors.New("REPORT_NETWORK_RULE_IDENTITY_INVALID")
		}
		rules = append(rules, base.Rules...)
		canonical, err := json.Marshal(rules)
		if err != nil {
			return err
		}
		if contentHash(canonical) != snapshot.RulesHash {
			return errors.New("REPORT_NETWORK_SNAPSHOT_HASH_MISMATCH")
		}
		if err := write("network/snapshots/"+snapshot.Version+".json", original); err != nil {
			return err
		}
	}
	return nil
}
