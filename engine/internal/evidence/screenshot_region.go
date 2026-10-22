package evidence

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"errors"
	"image"
	"image/png"
	"math"
)

// PutScreenshotRegionPinned derives pixels itself from a proven masked capture;
// callers supply geometry, never replacement image bytes or a masking claim.
func (s *Store) PutScreenshotRegionPinned(ctx context.Context, workspace, sourceRef string, bounds []int64, maxDimension, maxBytes int) (contracts.EvidenceItem, int, int, func(), error) {
	fail := func(err error) (contracts.EvidenceItem, int, int, func(), error) {
		return contracts.EvidenceItem{}, 0, 0, nil, err
	}
	if len(bounds) != 4 || maxDimension < 1 || maxDimension > 1280 || maxBytes < 1 || maxBytes > 2<<20 {
		return fail(errors.New("SCREENSHOT_REGION_INVALID"))
	}
	pc, revision, err := s.preparePrivacy(ctx, workspace)
	if err != nil {
		return fail(err)
	}
	raw, item, releaseRead, err := s.ReadModelOwned(ctx, sourceRef, workspace, pc)
	if err != nil {
		return fail(err)
	}
	defer releaseRead()
	if item.Kind != "screenshot" || item.Sensitive || item.Mask != "masked" || item.Truncated || len(raw) > 32<<20 {
		return fail(errors.New("SCREENSHOT_SOURCE_UNVERIFIED"))
	}
	var source policyProof
	if _, err := s.DB.GetInWorkspace(ctx, "evidence_policy", sourceRef, workspace, &source); err != nil {
		return fail(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
		return fail(errors.New("SCREENSHOT_IMAGE_BUDGET_EXCEEDED"))
	}
	if bounds[0] < 0 || bounds[1] < 0 || bounds[2] > int64(cfg.Width) || bounds[3] > int64(cfg.Height) || bounds[2] <= bounds[0] || bounds[3] <= bounds[1] {
		return fail(errors.New("SCREENSHOT_REGION_INVALID"))
	}
	full, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return fail(err)
	}
	region := image.Rect(int(bounds[0]), int(bounds[1]), int(bounds[2]), int(bounds[3]))
	scale := math.Min(1, float64(maxDimension)/float64(max(region.Dx(), region.Dy())))
	for attempt := 0; attempt < 8; attempt++ {
		width, height := max(1, int(math.Round(float64(region.Dx())*scale))), max(1, int(math.Round(float64(region.Dy())*scale)))
		frame := image.NewNRGBA(image.Rect(0, 0, width, height))
		for y := 0; y < height; y++ {
			if err := ctx.Err(); err != nil {
				return fail(err)
			}
			for x := 0; x < width; x++ {
				frame.Set(x, y, full.At(region.Min.X+x*region.Dx()/width, region.Min.Y+y*region.Dy()/height))
			}
		}
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, frame); err != nil {
			return fail(err)
		}
		if encoded.Len() > maxBytes {
			scale *= 0.75
			continue
		}
		source.DerivedFrom, source.SourceHash, source.SourceBounds, source.Width, source.Height = sourceRef, item.Hash, append([]int64(nil), bounds...), width, height
		items, release, err := s.publisher.publish(ctx, s, workspace, []publicationWrite{{StageWrite: StageWrite{Kind: "screenshot", Body: encoded.Bytes(), Mask: "masked"}, derivedCapture: &source}}, pc, revision, true, nil)
		if err != nil {
			return fail(err)
		}
		return items[0], width, height, release, nil
	}
	return fail(errors.New("SCREENSHOT_REGION_IMAGE_BUDGET_EXCEEDED"))
}
