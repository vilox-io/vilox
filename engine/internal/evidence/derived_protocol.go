package evidence

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"encoding/json"
	"errors"
)

// PutProtocolPinned accepts only concrete Engine-derived records. Ordinary
// JSON maps, including maps with protocol-looking keys, keep normal redaction.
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
	pc, revision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	var source contracts.Observation
	if _, err := s.DB.GetInWorkspace(ctx, "observation", observationID, workspace, &source); err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	if source.PrivacyFingerprint != pc.Fingerprint() || source.Mask != "masked" || !source.AfterSettled || source.ScreenshotRef != screenshotRef || source.DeviceID != deviceID || source.CaptureSeq != captureSeq || source.AppContext != appContext {
		return contracts.EvidenceItem{}, nil, errors.New("EVIDENCE_PROTOCOL_CAPTURE_CHANGED")
	}
	body, err := json.Marshal(value)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	items, release, err := s.publisher.publish(ctx, s, workspace, []publicationWrite{{StageWrite: StageWrite{Kind: kind, Body: body, Mask: "masked"}, protocol: true}}, pc, revision, true, nil)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	return items[0], release, nil
}

func redactProtocolEvidence(pc *privacy.Context, kind string, raw []byte) ([]byte, error) {
	var value any
	switch kind {
	case "screen_text":
		value = &contracts.ScreenTextReadResult{}
	case "visual_target":
		value = &contracts.VisualTargetResult{}
	default:
		return nil, errors.New("EVIDENCE_PROTOCOL_TYPE_UNSUPPORTED")
	}
	if err := contracts.DecodeJSON(raw, value); err != nil {
		return nil, err
	}
	return json.Marshal(pc.RedactValue(value))
}
