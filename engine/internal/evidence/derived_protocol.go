package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"errors"
)

// PutProtocolPinned accepts only concrete Engine-derived records. Ordinary
// JSON maps cannot claim capture provenance.
// A result's own evidenceId is empty inside its immutable evidence; the caller
// adds that self-reference only to the returned result and durable parent.
func (s *Store) PutProtocolPinned(ctx context.Context, workspace string, value any) (contracts.EvidenceItem, func(), error) {
	var kind string
	var observationID, screenshotRef, deviceID, captureSeq, appContext string
	switch result := value.(type) {
	case contracts.ScreenTextReadResult:
		kind = "screen_text"
		observationID, screenshotRef, deviceID, captureSeq, appContext = result.ObservationID, result.ScreenshotRef, result.DeviceID, result.CaptureSeq, result.AppContext
	case contracts.VisualTargetResult:
		kind = "visual_target"
		observationID, screenshotRef, deviceID, captureSeq, appContext = result.ObservationID, result.ScreenshotRef, result.DeviceID, result.CaptureSeq, result.AppContext
	default:
		return contracts.EvidenceItem{}, nil, errors.New("EVIDENCE_PROTOCOL_TYPE_UNSUPPORTED")
	}
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	var source contracts.Observation
	if _, err := s.DB.GetInWorkspace(ctx, "observation", observationID, workspace, &source); err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	if !source.AfterSettled || source.ScreenshotRef != screenshotRef || source.DeviceID != deviceID || source.CaptureSeq != captureSeq || source.AppContext != appContext {
		return contracts.EvidenceItem{}, nil, errors.New("EVIDENCE_PROTOCOL_CAPTURE_CHANGED")
	}
	body, err := json.Marshal(value)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	items, release, err := s.publisher.publish(ctx, s, workspace, []publicationWrite{{StageWrite: StageWrite{Kind: kind, Body: body}}}, revision, true, nil)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	return items[0], release, nil
}
