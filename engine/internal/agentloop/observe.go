package agentloop

import (
	"context"
	"encoding/base64"
	"encoding/json"
)

func (s *Service) preserveObservation(ctx context.Context, workspace, method string, result any) (any, []EvidenceRef) {
	if s.Evidence == nil || method != "device.observe" {
		return result, nil
	}
	object, ok := result.(map[string]any)
	if !ok {
		return result, nil
	}
	refs := []EvidenceRef{}
	if encoded, ok := object["screenshot"].(string); ok && encoded != "" {
		if body, err := base64.StdEncoding.DecodeString(encoded); err == nil && len(body) != 0 {
			if item, err := s.Evidence.Put(ctx, workspace, "screenshot", body); err == nil {
				refs = append(refs, EvidenceRef{Kind: "screenshot", Ref: item.EvidenceID})
				object["screenshot"] = map[string]any{"evidenceId": item.EvidenceID, "bytes": len(body)}
			}
		}
	}
	if tree, present := object["tree"]; present && tree != nil {
		if body, err := json.Marshal(tree); err == nil && len(body) != 0 {
			if item, err := s.Evidence.Put(ctx, workspace, "tree", body); err == nil {
				refs = append(refs, EvidenceRef{Kind: "tree", Ref: item.EvidenceID})
				object["tree"] = map[string]any{"evidenceId": item.EvidenceID, "bytes": len(body)}
			}
		}
	}
	return object, refs
}
