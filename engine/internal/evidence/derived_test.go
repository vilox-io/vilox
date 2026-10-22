package evidence

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"image/png"
	"strings"
	"testing"
)

func TestScreenshotRegionKeepsCaptureProofAndRejectsUnprovenOrChangedSource(t *testing.T) {
	ev, workspace, _ := policyStore(t)
	ctx := context.Background()
	source, err := ev.PutCaptured(ctx, "w", "screenshot", policyCapture(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	region, width, height, release, err := ev.PutScreenshotRegionPinned(ctx, "w", source.EvidenceID, []int64{2, 4, 18, 12}, 8, 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if width != 8 || height != 4 || region.Sensitive || region.Mask != "masked" || region.AppContext != source.AppContext || region.CaptureSeq != source.CaptureSeq {
		t.Fatal(region, width, height)
	}
	pc, _ := ev.PrivacyContext(ctx, "w")
	raw, _, releaseRead, err := ev.ReadModelOwned(ctx, region.EvidenceID, "w", pc)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseRead()
	image, err := png.Decode(bytes.NewReader(raw))
	if err != nil || image.Bounds().Dx() != width || image.Bounds().Dy() != height {
		t.Fatal(image, err)
	}
	r, g, b, a := image.At(0, 0).RGBA()
	if r != 65535 || g != r || b != r || a != r {
		t.Fatal("derived pixels differ from proven source", r, g, b, a)
	}
	var proof policyProof
	if _, err := ev.DB.Get(ctx, "evidence_policy", region.EvidenceID, &proof); err != nil || proof.Source != "capture" || proof.DerivedFrom != source.EvidenceID || proof.SourceHash != source.Hash || proof.Width != width || proof.Height != height {
		t.Fatal(proof, err)
	}
	for _, invalid := range [][]int64{{-1, 0, 4, 4}, {0, 0, 25, 4}, {4, 4, 4, 8}} {
		if _, _, _, _, err := ev.PutScreenshotRegionPinned(ctx, "w", source.EvidenceID, invalid, 8, 2<<20); err == nil {
			t.Fatal("bad region accepted", invalid)
		}
	}
	unproven, err := ev.Put(ctx, "w", "screenshot", raw, false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := ev.PutScreenshotRegionPinned(ctx, "w", unproven.EvidenceID, []int64{0, 0, 4, 4}, 8, 2<<20); err == nil {
		t.Fatal("ordinary PNG promoted to capture")
	}
	workspace.Privacy["sensitiveSelectors"] = []any{map[string]any{"id": "label"}}
	if err := ev.DB.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := ev.PutScreenshotRegionPinned(ctx, "w", source.EvidenceID, []int64{0, 0, 4, 4}, 8, 2<<20); err == nil {
		t.Fatal("old source reauthorized after policy change")
	}
	pc, _ = ev.PrivacyContext(ctx, "w")
	if _, _, release, err := ev.ReadModelOwned(ctx, region.EvidenceID, "w", pc); err == nil {
		release()
		t.Fatal("derived crop escaped source policy generation")
	}
}

func TestDerivedProtocolPreservesOnlyTypedControlFields(t *testing.T) {
	ev, workspace, keys := policyStore(t)
	ctx := context.Background()
	initial, err := ev.PutCaptured(ctx, "w", "screenshot", policyCapture(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	secret := initial.Hash[:8]
	if err := keys.Set("secret/token", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	workspace.Policy["secretRefs"] = []any{"keychain:vilox/token"}
	if err := ev.DB.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	source, err := ev.PutCaptured(ctx, "w", "screenshot", policyCapture(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	pc, _ := ev.PrivacyContext(ctx, "w")
	observation := contracts.Observation{ObsID: "obs_" + secret, DeviceID: "device_" + secret, CaptureSeq: "1", AppContext: source.AppContext, ScreenshotRef: source.EvidenceID, PrivacyFingerprint: pc.Fingerprint(), Mask: "masked", AfterSettled: true}
	if err := ev.DB.Put(ctx, "observation", observation.ObsID, "w", observation); err != nil {
		t.Fatal(err)
	}
	result := contracts.ScreenTextReadResult{ResultID: "text_" + secret, ObservationID: observation.ObsID, DeviceID: observation.DeviceID, CaptureSeq: observation.CaptureSeq, AppContext: observation.AppContext, ScreenshotRef: source.EvidenceID, ImageHash: source.Hash, Width: 24, Height: 24, Source: "apple-vision", Config: contracts.ScreenTextConfig{Languages: []string{"en-US"}, RecognitionLevel: "accurate", Revision: 3}, Lines: []contracts.ScreenTextLine{{Text: "visible token " + secret, Bounds: []float64{2, 2, 12, 12}, Confidence: 1}}}
	item, release, err := ev.PutProtocolPinned(ctx, "w", result)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	raw, _, releaseRead, err := ev.ReadOwned(ctx, item.EvidenceID, "w", "viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseRead()
	var stored contracts.ScreenTextReadResult
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.ImageHash != source.Hash || stored.ObservationID != observation.ObsID || stored.DeviceID != observation.DeviceID || stored.ResultID != result.ResultID || len(stored.Lines) != 1 || strings.Contains(stored.Lines[0].Text, secret) {
		t.Fatal("protocol identity changed or text escaped", stored)
	}
	if _, _, err := ev.PutProtocolPinned(ctx, "w", map[string]any{"imageHash": source.Hash}); err == nil {
		t.Fatal("business map received protocol exemption")
	}
	ordinary, err := ev.Put(ctx, "w", "author_note", []byte(`{"imageHash":"`+source.Hash+`"}`), false, "masked")
	if err != nil {
		t.Fatal(err)
	}
	body, _, done, err := ev.ReadOwned(ctx, ordinary.EvidenceID, "w", "viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if bytes.Contains(body, []byte(secret)) {
		t.Fatal("ordinary data gained control identity exemption", string(body))
	}
	workspace.Privacy["sensitiveSelectors"] = []any{map[string]any{"id": "label"}}
	if err := ev.DB.Put(ctx, "workspace", "w", "w", workspace); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ev.PutProtocolPinned(ctx, "w", result); err == nil {
		t.Fatal("derived record published against another capture policy")
	}
}
