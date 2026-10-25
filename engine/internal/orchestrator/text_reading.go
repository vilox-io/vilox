package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"image/png"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/model"
	"dev.vilox/engine/internal/store"
)

func (o *Orchestrator) readText(ctx context.Context, workspace string, attempt contracts.Attempt, params contracts.AttemptAgentReadTextParams) (contracts.TextReading, error) {
	result := contracts.TextReading{}
	config, session, err := o.agentModelCapability(ctx, workspace, attempt.AttemptID, model.ReadTextCapability)
	if err != nil {
		return result, err
	}
	observation, _, err := o.perceptionObservation(ctx, workspace, attempt, contracts.ObservePixels, params.ObservationID)
	if err != nil {
		return result, err
	}
	imageRef := observation.ScreenshotRef
	image, item, release, err := o.Evidence.ReadOwned(ctx, imageRef, workspace)
	if err != nil {
		return result, err
	}
	defer release()
	shape, err := png.DecodeConfig(bytes.NewReader(image))
	if err != nil {
		return result, err
	}
	bounds := params.Bounds
	if len(bounds) == 0 {
		bounds = []int64{0, 0, int64(shape.Width), int64(shape.Height)}
	} else {
		crop, unpin, err := o.Evidence.PutScreenshotCropPinned(ctx, workspace, imageRef, bounds)
		if err != nil {
			return result, err
		}
		defer unpin()
		cropped, readItem, readRelease, err := o.Evidence.ReadOwned(ctx, crop.EvidenceID, workspace)
		if err != nil {
			return result, err
		}
		defer readRelease()
		image, item, imageRef = cropped, readItem, crop.EvidenceID
	}
	if item.Kind != "screenshot" {
		return result, errors.New("TEXT_IMAGE_INVALID")
	}
	reading, err := o.Model.ReadText(ctx, workspace, attempt.AttemptID, config, session, image)
	if err != nil {
		return result, err
	}
	// Results remain image facts. Their coordinates never become node IDs or
	// an input lease, and text reading exposes no click/type action.
	for index := range reading.Lines {
		for _, point := range reading.Lines[index].Polygon {
			point[0] += float64(bounds[0])
			point[1] += float64(bounds[1])
		}
	}
	kind := "vision-language"
	if config.Protocol == "rapidocr-api" {
		kind = "ocr"
	}
	result = contracts.TextReading{ReadingID: store.ID("reading"), ObservationID: observation.ObsID, DeviceID: attempt.DeviceID, CaptureSeq: observation.CaptureSeq, AppContext: observation.AppContext,
		Frame:  contracts.ImageRegion{EvidenceRef: imageRef, SourceScreenshotRef: observation.ScreenshotRef, SourceBounds: bounds, Width: bounds[2] - bounds[0], Height: bounds[3] - bounds[1]},
		Reader: contracts.TextReaderIdentity{ConnectionID: config.ConnectionID, Protocol: config.Protocol, ConfiguredModel: config.Model, Kind: kind}, Status: reading.Status, Lines: reading.Lines, DurationMs: reading.DurationMs, EvidenceRefs: nonEmptyRefs(observation.ScreenshotRef, imageRef)}
	if err := contracts.Validate("TextReading", result); err != nil {
		return result, err
	}
	item, unpin, err := o.Evidence.PutTextReadingPinned(ctx, workspace, result)
	if err != nil {
		return result, err
	}
	defer unpin()
	result.EvidenceID = item.EvidenceID
	result.EvidenceRefs = appendUnique(result.EvidenceRefs, item.EvidenceID)
	return result, o.addAttemptEvidence(ctx, workspace, attempt.AttemptID, result.EvidenceRefs)
}
