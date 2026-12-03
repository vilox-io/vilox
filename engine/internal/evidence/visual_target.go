package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
)

// PutVisualTargetPinned publishes a concrete visual result bound to an actual
// capture. Its evidenceId is attached by the caller after publication.
func (s *Store) PutVisualTargetPinned(ctx context.Context, workspace string, result contracts.VisualTargetResult) (contracts.EvidenceItem, func(), error) {
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	body, err := json.Marshal(result)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	items, release, err := s.publisher.publish(ctx, s, workspace, []publicationWrite{{StageWrite: StageWrite{Kind: "visual_target", Body: body}}}, revision, true, nil)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	return items[0], release, nil
}
