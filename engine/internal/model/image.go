package model

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"math"
)

// modelImageMaxEdge caps the longest side of an image sent to a provider.
// Full-size device screenshots carry detail no provider consumes at native
// resolution while their multi-megabyte payloads dominate the round trip.
const modelImageMaxEdge = 1280

// modelImageJPEGQuality trades a small amount of sharpness for an order of
// magnitude smaller payloads than the PNG screenshots devices produce.
const modelImageJPEGQuality = 85

// normalizeModelImage decodes the base64 screenshot, shrinks it to the edge
// cap and re-encodes it as JPEG. The original payload is kept when decoding
// fails, when the re-encoded image is empty, or when it is not smaller than
// the original bytes; the wire contract only ever carries the smaller of the
// two representations. Resizing is safe for every consumer: screen grounding
// boxes are normalized coordinates from 0 to 1000 relative to the full image
// and visual review compares whole-frame content, so neither depends on the
// original pixel dimensions.
func normalizeModelImage(encoded string) string {
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return encoded
	}
	source, _, err := image.Decode(bytes.NewReader(decoded))
	if err != nil {
		return encoded
	}
	scaled := scaleModelImage(source, modelImageMaxEdge)
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, scaled, &jpeg.Options{Quality: modelImageJPEGQuality}); err != nil {
		return encoded
	}
	if buffer.Len() == 0 || buffer.Len() >= len(decoded) {
		return encoded
	}
	return base64.StdEncoding.EncodeToString(buffer.Bytes())
}

// scaleModelImage downsamples with bilinear interpolation. The module tree
// has no resampling dependency and the root module files are outside the
// change scope, so the stdlib implements the filter here; bilinear is
// adequate for the downscale ratios mobile screenshots produce. Images
// already within the cap are returned unchanged.
func scaleModelImage(source image.Image, maxEdge int) image.Image {
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	longest := max(width, height)
	if longest <= maxEdge {
		return source
	}
	ratio := float64(maxEdge) / float64(longest)
	targetWidth := max(1, int(math.Round(float64(width)*ratio)))
	targetHeight := max(1, int(math.Round(float64(height)*ratio)))
	target := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	x0s := make([]int, targetWidth)
	x1s := make([]int, targetWidth)
	xFractions := make([]float64, targetWidth)
	for targetX := range x0s {
		x0, x1, fraction := bilinearAxis(targetX, targetWidth, width)
		x0s[targetX] = x0 + bounds.Min.X
		x1s[targetX] = x1 + bounds.Min.X
		xFractions[targetX] = fraction
	}
	for targetY := 0; targetY < targetHeight; targetY++ {
		y0, y1, yFraction := bilinearAxis(targetY, targetHeight, height)
		y0 += bounds.Min.Y
		y1 += bounds.Min.Y
		for targetX := 0; targetX < targetWidth; targetX++ {
			topLeft := sampleRGBA16(source, x0s[targetX], y0)
			topRight := sampleRGBA16(source, x1s[targetX], y0)
			bottomLeft := sampleRGBA16(source, x0s[targetX], y1)
			bottomRight := sampleRGBA16(source, x1s[targetX], y1)
			xFraction := xFractions[targetX]
			w00 := (1 - xFraction) * (1 - yFraction)
			w10 := xFraction * (1 - yFraction)
			w01 := (1 - xFraction) * yFraction
			w11 := xFraction * yFraction
			target.SetRGBA(targetX, targetY, blendRGBA16(topLeft, w00, topRight, w10, bottomLeft, w01, bottomRight, w11))
		}
	}
	return target
}

// bilinearAxis maps one target coordinate back to the two nearest source
// indices and the interpolation fraction between them, with indices clamped
// inside the source extent.
func bilinearAxis(target, targetLength, sourceLength int) (int, int, float64) {
	center := (float64(target)+0.5)*float64(sourceLength)/float64(targetLength) - 0.5
	if center < 0 {
		return 0, 0, 0
	}
	lower := int(math.Floor(center))
	fraction := center - float64(lower)
	upper := lower + 1
	if upper >= sourceLength {
		upper = sourceLength - 1
	}
	return lower, upper, fraction
}

// sampleRGBA16 reads the premultiplied 16-bit channels of one pixel.
func sampleRGBA16(source image.Image, x, y int) [4]float64 {
	r, g, b, a := source.At(x, y).RGBA()
	return [4]float64{float64(r), float64(g), float64(b), float64(a)}
}

// blendRGBA16 combines four corner pixels weighted in premultiplied 16-bit
// space and converts the result back to 8-bit channels.
func blendRGBA16(first [4]float64, firstWeight float64, second [4]float64, secondWeight float64, third [4]float64, thirdWeight float64, fourth [4]float64, fourthWeight float64) color.RGBA {
	channel := func(index int) uint8 {
		value := first[index]*firstWeight + second[index]*secondWeight + third[index]*thirdWeight + fourth[index]*fourthWeight
		return uint8(uint32(math.Round(value)) >> 8)
	}
	return color.RGBA{R: channel(0), G: channel(1), B: channel(2), A: channel(3)}
}
