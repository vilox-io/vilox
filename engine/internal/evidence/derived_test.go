package evidence

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"image/png"
	"testing"
)

func TestScreenshotRegionKeepsProvenanceAndRejectsUnprovenSource(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	source, err := ev.PutCaptured(ctx, "w", "screenshot", testCapture(t))
	if err != nil {
		t.Fatal(err)
	}
	region, width, height, release, err := ev.PutScreenshotRegionPinned(ctx, "w", source.EvidenceID, []int64{2, 4, 18, 12}, 8, 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if width != 8 || height != 4 || region.AppContext != source.AppContext || region.CaptureSeq != source.CaptureSeq {
		t.Fatal(region, width, height)
	}
	raw, _, done, err := ev.ReadModelOwned(ctx, region.EvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	frame, err := png.Decode(bytes.NewReader(raw))
	if err != nil || frame.Bounds().Dx() != width || frame.Bounds().Dy() != height {
		t.Fatal(frame, err)
	}
	r, g, b, a := frame.At(0, 0).RGBA()
	if r != 65535 || g != r || b != r || a != r {
		t.Fatal("derived pixels changed", r, g, b, a)
	}
	proof, err := ev.captureProof(ctx, region)
	if err != nil || proof.DerivedFrom != source.EvidenceID || proof.SourceHash != source.Hash || proof.Width != width || proof.Height != height {
		t.Fatal(proof, err)
	}
	for _, invalid := range [][]int64{{-1, 0, 4, 4}, {0, 0, 25, 4}, {4, 4, 4, 8}} {
		if _, _, _, _, err := ev.PutScreenshotRegionPinned(ctx, "w", source.EvidenceID, invalid, 8, 2<<20); err == nil {
			t.Fatal("invalid region accepted", invalid)
		}
	}
	unproven, err := ev.Put(ctx, "w", "screenshot", raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := ev.PutScreenshotRegionPinned(ctx, "w", unproven.EvidenceID, []int64{0, 0, 4, 4}, 8, 2<<20); err == nil {
		t.Fatal("ordinary image promoted to capture")
	}
	proof.Hash = "different-source-hash"
	if err := ev.DB.Put(ctx, "evidence_capture", region.EvidenceID, "w", proof); err != nil {
		t.Fatal(err)
	}
	if _, _, done, err := ev.ReadModelOwned(ctx, region.EvidenceID, "w"); err == nil {
		done()
		t.Fatal("changed capture identity accepted")
	}
}

func TestDerivedProtocolPreservesAllContentAndCaptureIdentity(t *testing.T) {
	ev, _ := evidenceFixture(t)
	ctx := context.Background()
	source, err := ev.PutCaptured(ctx, "w", "screenshot", testCapture(t))
	if err != nil {
		t.Fatal(err)
	}
	observation := contracts.Observation{ObsID: "obs_token", DeviceID: "device_token", CaptureSeq: "1", AppContext: source.AppContext, ScreenshotRef: source.EvidenceID, AfterSettled: true}
	if err := ev.DB.Put(ctx, "observation", observation.ObsID, "w", observation); err != nil {
		t.Fatal(err)
	}
	result := contracts.ScreenTextReadResult{ResultID: "text_token", ObservationID: observation.ObsID, DeviceID: observation.DeviceID, CaptureSeq: observation.CaptureSeq, AppContext: observation.AppContext, ScreenshotRef: source.EvidenceID, ImageHash: source.Hash, Width: 24, Height: 24, Source: "apple-vision", Config: contracts.ScreenTextConfig{Languages: []string{"en-US"}, RecognitionLevel: "accurate", Revision: 3}, Lines: []contracts.ScreenTextLine{{Text: "Token=password-cookie-original", Bounds: []float64{2, 2, 12, 12}, Confidence: 1}}}
	item, release, err := ev.PutProtocolPinned(ctx, "w", result)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	body, _, done, err := ev.ReadOwned(ctx, item.EvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	expected, _ := json.Marshal(result)
	if !bytes.Equal(body, expected) {
		t.Fatal("derived content or control identity changed", string(body))
	}
	if _, _, err := ev.PutProtocolPinned(ctx, "w", map[string]any{"imageHash": source.Hash}); err == nil {
		t.Fatal("arbitrary JSON promoted to derived protocol")
	}
	result.CaptureSeq = "other-capture"
	if _, _, err := ev.PutProtocolPinned(ctx, "w", result); err == nil {
		t.Fatal("mismatched capture published")
	}
}
