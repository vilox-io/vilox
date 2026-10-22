//go:build darwin && cgo

package screentext

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAppleVisionRecognizesKnownImageAndRejectsUnsupportedConfig(t *testing.T) {
	image, err := os.ReadFile("testdata/text.png")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := Recognize(ctx, image, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	text := ""
	for _, line := range result.Lines {
		text += line.Text
	}
	if !strings.Contains(text, "VILOX SEARCH") || result.Width != 700 || result.Height != 180 || len(result.ImageHash) != 64 || result.Source != "apple-vision" {
		t.Fatal("local OCR did not preserve image identity and text", result)
	}
	for _, change := range []func(*Config){
		func(c *Config) { c.Revision = 100 },
		func(c *Config) { c.Languages = []string{"not-a-supported-language"} },
	} {
		config := testConfig()
		change(&config)
		if _, err := Recognize(ctx, image, config); err == nil || !strings.Contains(err.Error(), "UNSUPPORTED") {
			t.Fatal("unsupported configuration was silently changed", err)
		}
	}
}
