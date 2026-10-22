package privacy

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
)

func BenchmarkCaptureMaskEncoding(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 768, 1664))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{245, 245, 248, 255}), image.Point{}, draw.Src)
	for y := 40; y < 1600; y += 56 {
		for x := 32; x < 700; x += 24 {
			draw.Draw(img, image.Rect(x, y, x+12, y+16), image.NewUniform(color.RGBA{uint8(y % 192), uint8(x % 192), 96, 255}), image.Point{}, draw.Src)
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		b.Fatal(err)
	}
	for _, masked := range []bool{false, true} {
		name, rects := "public", []Rect{}
		if masked {
			name, rects = "sensitive", []Rect{{32, 40, 700, 80}}
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			var size int
			for i := 0; i < b.N; i++ {
				out, status, err := Mask(encoded.Bytes(), rects, rects)
				if err != nil || status != "masked" {
					b.Fatal(status, err)
				}
				size = len(out)
			}
			b.ReportMetric(float64(size), "encoded-bytes")
		})
	}
}
