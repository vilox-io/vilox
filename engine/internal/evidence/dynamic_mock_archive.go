package evidence

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
)

func archivedNetworkEnvelope(report any) (map[string]any, error) {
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
	return envelope, nil
}

func archivedRuleSnapshots(report any) ([]contracts.NetworkRuleSnapshot, error) {
	envelope, err := archivedNetworkEnvelope(report)
	if err != nil {
		return nil, err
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

type archivedNetworkBinding struct {
	binding contracts.Binding
	body    []byte
}

func (s *Store) archivedNetworkBindings(ctx context.Context, workspace, runID string, report any, refs archiveRules) (map[string]archivedNetworkBinding, error) {
	envelope, err := archivedNetworkEnvelope(report)
	if err != nil {
		return nil, err
	}
	selected := map[string]string{}
	if value, exists := envelope["attempts"]; exists {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		var attempts []contracts.Attempt
		if contracts.DecodeJSON(raw, &attempts) != nil || attempts == nil {
			return nil, errors.New("REPORT_NETWORK_BINDING_SELECTION_INVALID")
		}
		for _, attempt := range attempts {
			if attempt.BindingID == "" {
				continue
			}
			if _, duplicate := selected[attempt.BindingID]; duplicate || attempt.AttemptID == "" || attempt.RunID != runID {
				return nil, errors.New("REPORT_NETWORK_BINDING_SELECTION_INVALID")
			}
			selected[attempt.BindingID] = attempt.AttemptID
		}
	}
	bindings := map[string]archivedNetworkBinding{}
	value, exists := envelope["networkBindingSnapshots"]
	if !exists && len(selected) == 0 {
		return bindings, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var snapshots []contracts.NetworkBindingSnapshot
	if contracts.DecodeJSON(raw, &snapshots) != nil || snapshots == nil || len(snapshots) != len(selected) {
		return nil, errors.New("REPORT_NETWORK_BINDING_RECEIPTS_REQUIRED")
	}
	for _, snapshot := range snapshots {
		if contracts.Validate("NetworkBindingSnapshot", snapshot) != nil || !archiveRuleID.MatchString(snapshot.BindingID) {
			return nil, errors.New("REPORT_NETWORK_BINDING_RECEIPT_INVALID")
		}
		if _, duplicate := bindings[snapshot.BindingID]; duplicate || selected[snapshot.BindingID] != snapshot.AttemptID {
			return nil, errors.New("REPORT_NETWORK_BINDING_SELECTION_INVALID")
		}
		original, err := base64.StdEncoding.Strict().DecodeString(snapshot.BodyBase64)
		if err != nil || contentHash(original) != snapshot.Sha256 {
			return nil, errors.New("REPORT_NETWORK_BINDING_HASH_MISMATCH")
		}
		var binding contracts.Binding
		if contracts.Validate("Binding", json.RawMessage(original)) != nil || contracts.DecodeJSON(original, &binding) != nil || binding.BindingID != snapshot.BindingID || binding.OwnerScope != "run" || binding.OwnerID != runID || binding.AttemptID != snapshot.AttemptID || binding.RuleRevision == "" {
			return nil, errors.New("REPORT_NETWORK_BINDING_IDENTITY_INVALID")
		}
		base, err := s.archivedDynamicRules(ctx, workspace, binding.RuleRevision, refs)
		if err != nil {
			return nil, err
		}
		if contracts.NetworkBindingScopeHash(base.RulesHash, binding.Environment) != binding.ScopeHash {
			return nil, errors.New("REPORT_NETWORK_BINDING_SCOPE_MISMATCH")
		}
		bindings[snapshot.BindingID] = archivedNetworkBinding{binding: binding, body: original}
	}
	return bindings, nil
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
	bindings, err := s.archivedNetworkBindings(ctx, workspace, runID, report, refs)
	if err != nil {
		return err
	}
	for id, receipt := range bindings {
		if err := write("network/bindings/"+id+".json", receipt.body); err != nil {
			return err
		}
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
		receipt, present := bindings[snapshot.BindingID]
		binding := receipt.binding
		if !present || binding.AttemptID != snapshot.AttemptID || binding.RuleRevision != snapshot.BaseRevision {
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
		if contracts.NetworkBindingScopeHash(base.RulesHash, binding.Environment) != binding.ScopeHash {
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
