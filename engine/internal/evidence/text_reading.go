package evidence

import (
	"context"
	"encoding/json"

	"dev.vilox/engine/internal/contracts"
)

func (s *Store) PutTextReadingPinned(ctx context.Context, workspace string, result contracts.TextReading) (contracts.EvidenceItem, func(), error) {
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	body, err := json.Marshal(result)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	items, release, err := s.publisher.publish(ctx, s, workspace, []publicationWrite{{StageWrite: StageWrite{Kind: "text_reading", Body: body}}}, revision, true, nil)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	return items[0], release, nil
}
