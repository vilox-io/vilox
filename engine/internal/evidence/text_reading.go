package evidence

import (
	"context"
	"encoding/json"
	"errors"

	"dev.vilox/engine/internal/contracts"
)

func (s *Store) PutTextReadingPinned(ctx context.Context, workspace string, result contracts.TextReading) (contracts.EvidenceItem, func(), error) {
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	var source contracts.Observation
	if _, err := s.DB.GetInWorkspace(ctx, "observation", result.ObservationID, workspace, &source); err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	if source.DeviceID != result.DeviceID || source.CaptureSeq != result.CaptureSeq || source.AppContext != result.AppContext || source.ScreenshotRef != result.Frame.SourceScreenshotRef || !source.AfterSettled {
		return contracts.EvidenceItem{}, nil, errors.New("TEXT_READING_CAPTURE_CHANGED")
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
