package providers

import (
	"bytes"
	"dev.vilox/engine/internal/contracts"
	"image"
	"image/png"
	"testing"
)

func TestObservationRejectsUnusableEvidenceBeforeReadiness(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 4, 8))); err != nil {
		t.Fatal(err)
	}
	device := contracts.Device{ProviderInstance: "p", Epoch: "1"}
	valid := func() RawObservation {
		return RawObservation{Screenshot: pngData.Bytes(), ProviderInstance: "p", Epoch: "1", CaptureSeq: "1", AppContext: "app", Viewport: map[string]any{"physicalSize": []int{4, 8}, "logicalSize": []int{2, 4}, "orientation": "portrait", "transform": []int{2, 0, 0, 2, 0, 0}}, Tree: []contracts.UINode{{NodeID: "a", Bounds: []int64{0, 0, 4, 8}}}}
	}
	if err := ValidateObservation(valid(), device); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*RawObservation){
		"empty image":        func(o *RawObservation) { o.Screenshot = nil },
		"wrong pixels":       func(o *RawObservation) { o.Viewport["physicalSize"] = []int{4, 9} },
		"singular transform": func(o *RawObservation) { o.Viewport["transform"] = []int{0, 0, 0, 0, 0, 0} },
		"offscreen node":     func(o *RawObservation) { o.Tree[0].Bounds[2] = 5 },
		"duplicate node":     func(o *RawObservation) { o.Tree = append(o.Tree, o.Tree[0]) },
		"stale epoch":        func(o *RawObservation) { o.Epoch = "2" },
		"wrong orientation":  func(o *RawObservation) { o.Viewport["orientation"] = "landscape" },
	} {
		t.Run(name, func(t *testing.T) {
			o := valid()
			mutate(&o)
			if err := ValidateObservation(o, device); err == nil {
				t.Fatal("invalid native observation accepted")
			}
		})
	}
}
