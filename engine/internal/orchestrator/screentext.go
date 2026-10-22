package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/screentext"
	"dev.vilox/engine/internal/store"
	"encoding/json"
	"errors"
)

func (o *Orchestrator) readScreenText(ctx context.Context, workspace string, attempt contracts.Attempt, params map[string]any) (map[string]any, error) {
	if err := contracts.Validate("AttemptScreenReadParams", params); err != nil {
		return nil, err
	}
	var config screentext.Config
	raw, err := json.Marshal(params["config"])
	if err != nil || json.Unmarshal(raw, &config) != nil {
		return nil, errors.New("SCREEN_TEXT_CONFIG_INVALID")
	}
	budget := durationParam(params, 30000)
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// One immutable, masked, settled capture supplies every line in this result.
	// OCR cannot replace native tree ownership or manufacture native node IDs.
	observation, err := o.agentObservation(ctx, workspace, attempt)
	if err != nil {
		return nil, err
	}
	image, item, releaseRead, err := o.Evidence.ReadOwned(ctx, observation.ScreenshotRef, workspace, "screen-text", false)
	if err != nil {
		return nil, err
	}
	defer releaseRead()
	result, err := screentext.Recognize(ctx, image, config)
	if err != nil {
		return nil, err
	}
	if result.ImageHash != item.Hash {
		return nil, errors.New("SCREEN_TEXT_IMAGE_IDENTITY_MISMATCH")
	}
	// The work belongs to the original attempt even if recognition was slow.
	// A cancelled/replaced control generation cannot publish a usable target.
	if err := o.Authority.ValidateCaptureRead(ctx, workspace, attempt.HoldID, observation); err != nil {
		return nil, err
	}
	value := map[string]any{
		"resultId": store.ID("screen_text"), "observationId": observation.ObsID,
		"captureSeq": observation.CaptureSeq, "deviceId": observation.DeviceID,
		"appContext": observation.AppContext, "screenshotRef": observation.ScreenshotRef,
		"source": result.Source, "imageHash": result.ImageHash, "width": result.Width,
		"height": result.Height, "config": result.Config, "lines": result.Lines,
	}
	raw, err = json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var protocol contracts.ScreenTextReadResult
	if err := contracts.DecodeJSON(raw, &protocol); err != nil {
		return nil, err
	}
	evidence, release, err := o.Evidence.PutProtocolPinned(ctx, workspace, protocol)
	if err != nil {
		return nil, err
	}
	defer release()
	protocol.EvidenceID = evidence.EvidenceID
	pc, guard, err := o.privacyBoundary(ctx, workspace)
	if err != nil {
		return nil, err
	}
	if pc.Fingerprint() != observation.PrivacyFingerprint {
		return nil, errors.New("OBSERVATION_PRIVACY_CHANGED")
	}
	value = pc.RedactValue(protocol).(map[string]any)
	if err := o.checkPrivacyRevision(ctx, guard); err != nil {
		return nil, err
	}
	if err := contracts.Validate("ScreenTextReadResult", value); err != nil {
		return nil, err
	}
	if err := o.addAttemptEvidence(ctx, workspace, attempt.AttemptID, []string{observation.ScreenshotRef, evidence.EvidenceID}); err != nil {
		return nil, err
	}
	return value, nil
}
