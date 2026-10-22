package privacy

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
)

func TestMaskEncodingPreservesPixelsAndOpaqueBlackout(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 17, 13))
	for y := 0; y < 13; y++ {
		for x := 0; x < 17; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 13), uint8(y * 17), uint8(x + y), uint8((x + y) * 8)})
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		t.Fatal(err)
	}
	// Compare decoded pixels, including alpha, rather than PNG compression
	// bytes. The sensitive path retains the established RGBA conversion.
	for _, masked := range []bool{false, true} {
		name, rects := "public", []Rect{}
		if masked {
			name, rects = "sensitive", []Rect{{2, 3, 11, 9}}
		}
		t.Run(name, func(t *testing.T) {
			var expected image.Image = img
			if masked {
				legacy := image.NewRGBA(img.Bounds())
				draw.Draw(legacy, img.Bounds(), img, image.Point{}, draw.Src)
				draw.Draw(legacy, image.Rect(2, 3, 11, 9), image.NewUniform(color.Black), image.Point{}, draw.Src)
				var baseline bytes.Buffer
				if err := png.Encode(&baseline, legacy); err != nil {
					t.Fatal(err)
				}
				var err error
				expected, err = png.Decode(&baseline)
				if err != nil {
					t.Fatal(err)
				}
			}
			out, status, err := Mask(raw.Bytes(), rects, rects)
			if err != nil || status != "masked" {
				t.Fatal(status, err)
			}
			decoded, err := png.Decode(bytes.NewReader(out))
			if err != nil || decoded.Bounds() != img.Bounds() {
				t.Fatal("invalid output geometry", err)
			}
			for y := 0; y < 13; y++ {
				for x := 0; x < 17; x++ {
					want := expected.At(x, y)
					r, g, b, a := decoded.At(x, y).RGBA()
					wr, wg, wb, wa := want.RGBA()
					if r != wr || g != wg || b != wb || a != wa {
						t.Fatalf("pixel %d,%d changed: got %v want %v", x, y, decoded.At(x, y), want)
					}
				}
			}
		})
	}
}

func TestMaskEncodingRejectsMalformedImageAndInvalidRect(t *testing.T) {
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewGray(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	for _, rects := range [][]Rect{{{-1, 0, 1, 1}}, {{0, 0, 5, 1}}, {{2, 0, 1, 1}}} {
		if _, status, err := Mask(raw.Bytes(), rects, rects); err == nil || status != "mask_unreliable" {
			t.Fatal("invalid rectangle accepted", rects, status, err)
		}
	}
	for _, invalid := range [][]byte{[]byte("not an image"), raw.Bytes()[:len(raw.Bytes())/2]} {
		if _, status, err := Mask(invalid, nil, nil); err == nil || status != "mask_unreliable" {
			t.Fatal("invalid image accepted", status, err)
		}
	}
}
