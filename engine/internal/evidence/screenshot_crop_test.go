package evidence

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestTextCropKeepsOriginalPixelsResolutionAndSourceCoordinates(t *testing.T) {
	s, _ := evidenceFixture(t)
	ctx := context.Background()
	capture := testCapture(t)
	frame := image.NewNRGBA(image.Rect(0, 0, 1500, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 1500; x++ {
			frame.SetNRGBA(x, y, color.NRGBA{uint8(x % 251), uint8(y), 127, 255})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, frame); err != nil {
		t.Fatal(err)
	}
	capture.Screenshot = data.Bytes()
	source, err := s.PutCaptured(ctx, "w", "screenshot", capture)
	if err != nil {
		t.Fatal(err)
	}
	item, release, err := s.PutScreenshotCropPinned(ctx, "w", source.EvidenceID, []int64{7, 3, 1497, 29})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	raw, _, done, err := s.ReadOwned(ctx, item.EvidenceID, "w")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	actual, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if actual.Bounds().Dx() != 1490 || actual.Bounds().Dy() != 26 {
		t.Fatal("text crop resized", actual.Bounds())
	}
	for y := 0; y < 26; y++ {
		for x := 0; x < 1490; x++ {
			r, g, b, a := actual.At(x, y).RGBA()
			er, eg, eb, ea := frame.At(x+7, y+3).RGBA()
			if r != er || g != eg || b != eb || a != ea {
				t.Fatal("changed pixel", x, y)
			}
		}
	}
	proof, err := s.captureProof(ctx, item)
	if err != nil || proof.DerivedFrom != source.EvidenceID || proof.SourceBounds[0] != 7 || proof.Width != 1490 {
		t.Fatal(proof, err)
	}
	for _, bounds := range [][]int64{{-1, 0, 2, 2}, {0, 0, 1501, 2}, {4, 4, 4, 8}} {
		if _, _, err := s.PutScreenshotCropPinned(ctx, "w", source.EvidenceID, bounds); err == nil {
			t.Fatal("invalid crop accepted", bounds)
		}
	}
}
