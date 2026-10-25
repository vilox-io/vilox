package evidence

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"image/png"

	"dev.vilox/engine/internal/contracts"
)

// PutScreenshotCropPinned preserves every source pixel. OCR cannot silently
// inherit the thumbnail resize policy used for coarse visual grounding.
func (s *Store) PutScreenshotCropPinned(ctx context.Context, workspace, sourceRef string, bounds []int64) (contracts.EvidenceItem, func(), error) {
	revision, err := s.workspaceRevision(ctx, workspace)
	if err != nil {
		return contracts.EvidenceItem{}, nil, err
	}
	raw, item, release, err := s.ReadOwned(ctx, sourceRef, workspace)
	if err != nil {
		return item, nil, err
	}
	defer release()
	proof, err := s.captureProof(ctx, item)
	if err != nil {
		return item, nil, err
	}
	config, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || len(bounds) != 4 || bounds[0] < 0 || bounds[1] < 0 || bounds[2] > int64(config.Width) || bounds[3] > int64(config.Height) || bounds[2] <= bounds[0] || bounds[3] <= bounds[1] {
		return item, nil, errors.New("SCREENSHOT_REGION_INVALID")
	}
	source, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return item, nil, err
	}
	frame := image.NewNRGBA(image.Rect(0, 0, int(bounds[2]-bounds[0]), int(bounds[3]-bounds[1])))
	if err := ctx.Err(); err != nil {
		return item, nil, err
	}
	draw.Draw(frame, frame.Bounds(), source, image.Pt(int(bounds[0]), int(bounds[1])), draw.Src)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, frame); err != nil {
		return item, nil, err
	}
	proof.DerivedFrom, proof.SourceHash, proof.SourceBounds, proof.Width, proof.Height = sourceRef, item.Hash, append([]int64(nil), bounds...), frame.Bounds().Dx(), frame.Bounds().Dy()
	items, unpin, err := s.publisher.publish(ctx, s, workspace, []publicationWrite{{StageWrite: StageWrite{Kind: "screenshot", Body: encoded.Bytes()}, derivedCapture: &proof}}, revision, true, nil)
	if err != nil {
		return item, nil, err
	}
	return items[0], unpin, nil
}
