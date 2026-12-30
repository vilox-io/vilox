package orchestrator

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func TestProfileKeyFormatAndBuckets(t *testing.T) {
	profile := profileFromObservation("android", map[string]any{
		"physicalSize": []any{1236.0, 2745.0},
		"logicalSize":  []any{412.0, 915.0},
		"theme":        "light",
	}, nil)
	want := "android-portrait-412x915dp-d3-font1-light-locale.default"
	if got := profile.key(); got != want {
		t.Fatalf("key %q want %q", got, want)
	}
	for _, token := range strings.Split(profile.key(), "-") {
		if token == "" || strings.ContainsAny(token, `/\:*?"<>|`) {
			t.Fatalf("illegal token %q in key %q", token, profile.key())
		}
	}
	for _, input := range []float64{2.75, 2.9, 3.0, 3.24} {
		if got := roundDensityBucket(input); got != 3 {
			t.Fatalf("density bucket of %.2f = %v want 3", input, got)
		}
	}
	if got := roundDensityBucket(2.74); got != 2.5 {
		t.Fatalf("density bucket 2.74 = %v want 2.5", got)
	}
}

func TestProfileDerivationFallbacksAndProvenance(t *testing.T) {
	transform := profileFromObservation("ios", map[string]any{
		"physicalSize": []any{1179.0, 2556.0},
		"transform":    []any{3.0, 0.0, 0.0, 3.0, 0.0, 0.0},
		"theme":        "dark",
		"locale":       "zh_CN",
		"fontScale":    1.25,
	}, nil)
	if transform.LogicalWidth != 393 || transform.LogicalHeight != 852 {
		t.Fatalf("transform logical size %d x %d", transform.LogicalWidth, transform.LogicalHeight)
	}
	if transform.Sources["logicalViewport"] != "transform" {
		t.Fatalf("logical source %q", transform.Sources["logicalViewport"])
	}
	if transform.DensityBucket != 3 || transform.FontScaleBucket != 1.3 || transform.Locale != "zh-cn" || transform.Theme != "dark" {
		t.Fatalf("profile %+v", transform)
	}
	if !strings.Contains(transform.key(), "-d3-font1.3-dark-locale.zh-cn") {
		t.Fatalf("key %q", transform.key())
	}
	fallback := profileFromObservation("android", map[string]any{
		"physicalSize": []any{720.0, 1600.0},
	}, nil)
	if fallback.LogicalWidth != 720 || fallback.LogicalHeight != 1600 || fallback.Sources["logicalViewport"] != "physicalSize" {
		t.Fatalf("physical fallback %+v", fallback)
	}
	if fallback.Sources["fontScale"] != "default" || fallback.Sources["locale"] != "default" {
		t.Fatalf("fallback sources %v", fallback.Sources)
	}
}

func pngFrame(t *testing.T, width, height int, marker image.Rectangle) []byte {
	t.Helper()
	frame := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			frame.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	for y := marker.Min.Y; y < marker.Max.Y; y++ {
		for x := marker.Min.X; x < marker.Max.X; x++ {
			frame.SetRGBA(x, y, color.RGBA{R: 200, G: 0, B: 0, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, frame); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestVisualTargetCropPhysicalBounds(t *testing.T) {
	target := &visualTarget{
		Selector: json.RawMessage(`{"id":"card"}`),
		Expand:   []float64{0.5, 0.5, 0.5, 0.5},
	}
	observation := contracts.Observation{
		TreeStructure: "hierarchical",
		TreeComplete:  boolPointer(true),
		Viewport: map[string]any{
			"physicalSize": []any{1080.0, 2400.0},
			"logicalSize":  []any{360.0, 800.0},
			"transform":    []any{3.0, 0.0, 0.0, 3.0, 0.0, 0.0},
		},
		Tree: []contracts.UINode{{
			NodeID: "n1", ID: "card", Bounds: []int64{20, 30, 60, 70}, Enabled: true,
		}},
	}
	screenshot := pngFrame(t, 1080, 2400, image.Rect(20, 30, 60, 70))
	cropped, bounds, err := cropVisualTarget(observation, screenshot, target)
	if err != nil {
		t.Fatal(err)
	}
	if bounds != [4]int{0, 10, 80, 90} {
		t.Fatalf("bounds %v", bounds)
	}
	decoded, err := png.Decode(bytes.NewReader(cropped))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds().Dx() != 80 || decoded.Bounds().Dy() != 80 {
		t.Fatalf("size %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}
}

func TestVisualTargetCropMapsDownscaledScreenshot(t *testing.T) {
	target := &visualTarget{Selector: json.RawMessage(`{"id":"card"}`)}
	observation := contracts.Observation{
		TreeStructure: "hierarchical",
		TreeComplete:  boolPointer(true),
		Viewport: map[string]any{
			"physicalSize": []any{1440.0, 3200.0},
			"logicalSize":  []any{360.0, 800.0},
			"transform":    []any{4.0, 0.0, 0.0, 4.0, 0.0, 0.0},
		},
		Tree: []contracts.UINode{{
			NodeID: "n1", ID: "card", Bounds: []int64{400, 800, 600, 1000}, Enabled: true,
		}},
	}
	// Archived screenshots can be downscaled to long side 1600.
	screenshot := pngFrame(t, 720, 1600, image.Rect(200, 400, 300, 500))
	cropped, bounds, err := cropVisualTarget(observation, screenshot, target)
	if err != nil {
		t.Fatal(err)
	}
	if bounds != [4]int{200, 400, 300, 500} {
		t.Fatalf("bounds %v", bounds)
	}
	decoded, err := png.Decode(bytes.NewReader(cropped))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds().Dx() != 100 || decoded.Bounds().Dy() != 100 {
		t.Fatalf("size %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}
}

func TestVisualTargetErrorsAreExplicit(t *testing.T) {
	target := &visualTarget{Selector: json.RawMessage(`{"id":"card"}`)}
	frame := image.NewRGBA(image.Rect(0, 0, 100, 100))
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, frame); err != nil {
		t.Fatal(err)
	}
	missing := contracts.Observation{
		TreeStructure: "hierarchical",
		TreeComplete:  boolPointer(true),
		Tree:          []contracts.UINode{{NodeID: "n1", ID: "other", Enabled: true}},
	}
	if _, _, err := cropVisualTarget(missing, encoded.Bytes(), target); err == nil || !strings.Contains(err.Error(), "VISUAL_TARGET_NOT_FOUND") {
		t.Fatalf("missing target error %v", err)
	}
	ambiguous := contracts.Observation{
		TreeStructure: "hierarchical",
		TreeComplete:  boolPointer(true),
		Tree: []contracts.UINode{
			{NodeID: "n1", ID: "card", Bounds: []int64{1, 1, 10, 10}, Enabled: true},
			{NodeID: "n2", ID: "card", Bounds: []int64{20, 20, 30, 30}, Enabled: true},
		},
	}
	if _, _, err := cropVisualTarget(ambiguous, encoded.Bytes(), target); err == nil || !strings.Contains(err.Error(), "VISUAL_TARGET_AMBIGUOUS") {
		t.Fatalf("ambiguous target error %v", err)
	}
}
