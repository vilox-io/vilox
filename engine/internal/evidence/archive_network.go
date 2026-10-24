package evidence

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"sort"

	"dev.vilox/engine/internal/contracts"
)

var archiveRuleID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`)

type archiveRules map[string]bool

func (refs archiveRules) add(id string) error {
	if !archiveRuleID.MatchString(id) {
		return errors.New("REPORT_NETWORK_RULE_REFERENCE_INVALID")
	}
	refs[id] = true
	return nil
}

// Only the report producer's reserved manifest names assets. Never interpret
// a similarly named field inside a request body, author note or model output.
func reportArchiveRules(report any) (archiveRules, error) {
	refs := archiveRules{}
	envelope, ok := report.(map[string]any)
	if !ok {
		return nil, errors.New("REPORT_NETWORK_MANIFEST_INVALID")
	}
	if encoded, ok := envelope["sealedPayloadBase64"].(string); ok {
		// exportReport has already checked the sealed payload digest. References
		// come from those original bytes, not a mutable copy of envelope fields.
		body, err := base64.StdEncoding.DecodeString(encoded)
		var sealed map[string]any
		if err != nil || contracts.DecodeJSON(body, &sealed) != nil {
			return nil, errors.New("REPORT_NETWORK_MANIFEST_INVALID")
		}
		envelope = sealed
	}
	if value, present := envelope["networkRuleRevisions"]; present {
		ids, ok := value.([]any)
		if !ok {
			return nil, errors.New("REPORT_NETWORK_MANIFEST_INVALID")
		}
		for _, value := range ids {
			id, ok := value.(string)
			if !ok {
				return nil, errors.New("REPORT_NETWORK_RULE_REFERENCE_INVALID")
			}
			if err := refs.add(id); err != nil {
				return nil, err
			}
		}
	}
	return refs, nil
}

func (refs archiveRules) flow(data []byte) error {
	var flow contracts.Flow
	if err := contracts.DecodeJSON(data, &flow); err != nil {
		return err
	}
	if flow.RuleRevision != "" {
		if err := refs.add(flow.RuleRevision); err != nil {
			return err
		}
	}
	if flow.MockState != nil && (flow.RuleRevision == "" || flow.MockState.RuleRevision != flow.RuleRevision) {
		return errors.New("REPORT_NETWORK_RULE_REFERENCE_INVALID")
	}
	return nil
}

// Rule revisions are immutable assets. Export their exact stored bytes, never
// a live head/counter: the original allocation and seal-time state facts already
// belong to the report and captured Flow. Missing assets fail the export.
func (s *Store) writeArchiveRules(ctx context.Context, workspace string, refs archiveRules, write func(string, []byte) error) error {
	ids := make([]string, 0, len(refs))
	for id := range refs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		var raw json.RawMessage
		if _, err := s.DB.GetInWorkspace(ctx, "network_rule_revision", id, workspace, &raw); err != nil {
			return err
		}
		var identity struct {
			Revision    string `json:"revision"`
			WorkspaceID string `json:"workspaceId"`
		}
		if json.Unmarshal(raw, &identity) != nil || identity.Revision != id || identity.WorkspaceID != workspace {
			return errors.New("REPORT_NETWORK_RULE_IDENTITY_INVALID")
		}
		if err := write("network/rules/"+id+".json", raw); err != nil {
			return err
		}
	}
	return nil
}
