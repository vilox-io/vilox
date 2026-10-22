package screentext

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"math"
	"testing"
)

func testConfig() Config {
	return Config{Languages: []string{"en-US"}, Revision: 3, RecognitionLevel: "accurate"}
}

func TestConfigAndImageAdmission(t *testing.T) {
	for _, change := range []func(*Config){
		func(c *Config) { c.Languages = nil },
		func(c *Config) { c.Languages = []string{"en-US", "en-US"} },
		func(c *Config) { c.Revision = 0 },
		func(c *Config) { c.RecognitionLevel = "unknown" },
		func(c *Config) { c.MinimumTextHeight = math.NaN() },
	} {
		config := testConfig()
		change(&config)
		if err := config.Validate(); err == nil {
			t.Fatal("invalid config accepted", config)
		}
	}
	if _, err := Recognize(context.Background(), []byte("not a PNG"), testConfig()); err == nil || err.Error() != "SCREEN_TEXT_IMAGE_INVALID" {
		t.Fatal("invalid image reached recognizer", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Recognize(ctx, nil, testConfig()); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled admission continued", err)
	}
	var large bytes.Buffer
	if err := png.Encode(&large, image.NewGray(image.Rect(0, 0, 16385, 1))); err != nil {
		t.Fatal(err)
	}
	if _, err := Recognize(context.Background(), large.Bytes(), testConfig()); err == nil || err.Error() != "SCREEN_TEXT_IMAGE_INVALID" {
		t.Fatal("oversized image accepted", err)
	}
}

func TestOutputGeometryIsCompleteAndFinite(t *testing.T) {
	line := Line{Text: "Search", Confidence: 0.9, Bounds: []float64{4, 5, 80, 30}}
	if err := validateLines([]Line{line}, 100, 100); err != nil {
		t.Fatal(err)
	}
	for _, bounds := range [][]float64{{-1, 0, 30, 30}, {0, 0, 0, 30}, {0, 0, 101, 30}, {0, 0, 30, math.Inf(1)}, {1, 2}} {
		line.Bounds = bounds
		if err := validateLines([]Line{line}, 100, 100); err == nil {
			t.Fatal("invalid geometry accepted", bounds)
		}
	}
}
