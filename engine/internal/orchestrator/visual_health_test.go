package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vilox-io/vilox/engine/contracts"
)

func pngBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func solidImage(width, height int, pixel color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, pixel)
		}
	}
	return img
}

func richImage(width, height int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8((x*17 + y*3) % 255), G: uint8((y*13 + 40) % 255), B: uint8((x*9 + y*7) % 255), A: 255})
		}
	}
	return img
}

func visualHealthTools(t *testing.T) (string, string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Clean(filepath.Join("..", "..", "..", "worker", "dist", "visual-health.js"))
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("visual-health.js missing at %s: %v", script, err)
	}
	return node, script
}

func measureImage(t *testing.T, img image.Image, options map[string]any) visualHealthMetrics {
	t.Helper()
	node, script := visualHealthTools(t)
	settings, err := getVisualHealthOptions(map[string]any{"options": options})
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := runVisualHealthWorker(context.Background(), node, script, pngBytes(t, img), settings)
	if err != nil {
		t.Fatal(err)
	}
	return metrics
}

func TestVisualHealthRejectsSolidFrames(t *testing.T) {
	for _, pixel := range []color.NRGBA{{R: 255, G: 255, B: 255, A: 255}, {A: 255}} {
		metrics := measureImage(t, solidImage(16, 16, pixel), nil)
		if metrics.Pass {
			t.Fatalf("solid frame passed: %+v", metrics)
		}
		if !strings.HasPrefix(visualHealthAssertionError(metrics).Error(), "ASSERTION_FAILED: visual health check failed: stdDev=") {
			t.Fatalf("failure message = %s", visualHealthAssertionError(metrics))
		}
		facts := visualHealthFacts(metrics, visualHealthSettings{}, profileFromObservation("android", map[string]any{
			"physicalSize": []any{float64(16), float64(16)}, "logicalSize": []any{float64(16), float64(16)},
			"orientation": "portrait", "theme": "light",
		}, nil))
		for _, key := range []string{"stdDev", "dominantRatio", "uniqueColors", "contrast", "pixelCount", "profile"} {
			if _, ok := facts[key]; !ok {
				t.Fatalf("facts missing %s: %#v", key, facts)
			}
		}
	}
}

func TestVisualHealthAcceptsRichAndSmallChange(t *testing.T) {
	base := richImage(48, 48)
	changed := image.NewNRGBA(base.Rect)
	copy(changed.Pix, base.Pix)
	changed.SetNRGBA(3, 3, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	for _, img := range []*image.NRGBA{base, changed} {
		metrics := measureImage(t, img, nil)
		if !metrics.Pass {
			t.Fatalf("rich frame rejected: %+v", metrics)
		}
	}
}

func TestVisualHealthIgnoreRegionsKeepOuterContent(t *testing.T) {
	img := solidImage(100, 100, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	for y := 0; y < 100; y++ {
		img.SetNRGBA(0, y, color.NRGBA{R: uint8((y * 3) % 256), G: uint8((y * 5) % 256), B: uint8(40 + (y % 180)), A: 255})
		img.SetNRGBA(1, y, color.NRGBA{R: uint8((y * 7) % 256), G: uint8(20 + y%200), B: uint8((255 - y) % 256), A: 255})
	}
	blocked := measureImage(t, img, nil)
	if blocked.Pass || blocked.DominantRatio <= 0.97 {
		t.Fatalf("dynamic area should dominate, got %+v", blocked)
	}
	kept := measureImage(t, img, map[string]any{"ignoreRegions": []any{map[string]any{"x1": 0.02, "y1": 0.0, "x2": 1.0, "y2": 1.0}}})
	if !kept.Pass {
		t.Fatalf("outer content rejected after ignore: %+v", kept)
	}
}

func TestVisualHealthMinUniqueColors(t *testing.T) {
	img := solidImage(80, 80, color.NRGBA{A: 255})
	colors := []color.NRGBA{{A: 255}, {R: 255, G: 255, B: 255, A: 255}, {R: 255, A: 255}, {B: 255, A: 255}}
	for index, pixel := range colors {
		x0, y0 := (index%2)*40, (index/2)*40
		for y := y0; y < y0+40; y++ {
			for x := x0; x < x0+40; x++ {
				img.SetNRGBA(x, y, pixel)
			}
		}
	}
	rejected := measureImage(t, img, nil)
	if rejected.Pass || rejected.UniqueColors >= 8 {
		t.Fatalf("four colors should miss the default unique floor: %+v", rejected)
	}
	accepted := measureImage(t, img, map[string]any{"minUniqueColors": 4})
	if !accepted.Pass || accepted.UniqueColors != 4 {
		t.Fatalf("minUniqueColors=4 should pass four colors: %+v", accepted)
	}
}

func TestVisualHealthTargetCropScale(t *testing.T) {
	complete := true
	node := contracts.UINode{NodeID: "card", ID: "card", Enabled: true, Text: "card", Bounds: []int64{100, 40, 300, 160}}
	observation := contracts.Observation{
		Projection: "combined", TreeStructure: "hierarchical", TreeComplete: &complete,
		Viewport: map[string]any{
			"physicalSize": []any{float64(400), float64(200)},
			"logicalSize":  []any{float64(200), float64(100)},
			"transform":    []any{float64(2), float64(0), float64(0), float64(2), float64(0), float64(0)},
		},
		Tree: []contracts.UINode{{NodeID: "root", Enabled: true, Bounds: []int64{0, 0, 400, 200}, Children: []contracts.UINode{node}}},
	}
	selector, _ := json.Marshal(map[string]any{"id": "card"})
	target := &visualTarget{Selector: selector}
	for _, tc := range []struct {
		width, height int
		want          [4]int
	}{{200, 100, [4]int{50, 20, 150, 80}}, {400, 200, [4]int{100, 40, 300, 160}}} {
		_, bounds, err := cropVisualTarget(observation, pngBytes(t, solidImage(tc.width, tc.height, color.NRGBA{R: 255, A: 255})), target)
		if err != nil {
			t.Fatal(err)
		}
		if bounds != tc.want {
			t.Fatalf("screenshot %dx%d bounds = %v, want %v", tc.width, tc.height, bounds, tc.want)
		}
	}
}

func TestVisualHealthTargetErrors(t *testing.T) {
	complete := true
	base := contracts.Observation{Projection: "combined", TreeStructure: "hierarchical", TreeComplete: &complete, Viewport: map[string]any{}}
	selector, _ := json.Marshal(map[string]any{"id": "card"})
	target := &visualTarget{Selector: selector}
	shot := pngBytes(t, solidImage(4, 4, color.NRGBA{A: 255}))
	_, _, missing := cropVisualTarget(base, shot, target)
	if mapVisualHealthTargetError(missing).Error() != "VISUAL_HEALTH_TARGET_NOT_FOUND" {
		t.Fatalf("missing target = %v", missing)
	}
	base.Tree = []contracts.UINode{{NodeID: "a", ID: "card", Enabled: true}, {NodeID: "b", ID: "card", Enabled: true}}
	_, _, ambiguous := cropVisualTarget(base, shot, target)
	if mapVisualHealthTargetError(ambiguous).Error() != "VISUAL_HEALTH_TARGET_AMBIGUOUS" {
		t.Fatalf("ambiguous target = %v", ambiguous)
	}
}

func TestVisualHealthRejectsInvalidOptions(t *testing.T) {
	_, err := getVisualHealthOptions(map[string]any{"options": map[string]any{"minStdDev": 200}})
	if err == nil || err.Error() != "VISUAL_HEALTH_STDDEV_INVALID" {
		t.Fatal(err)
	}
}
