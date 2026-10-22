package providers

import (
	"bytes"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"image"
	"image/png"
	"testing"
)

func TestObservationRejectsUnusableEvidenceBeforeReadiness(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 4, 8))); err != nil {
		t.Fatal(err)
	}
	device := contracts.Device{Platform: "android", ProviderInstance: "p", Epoch: "1", JournalInstanceID: "journal", ControllerBinding: "controller"}
	valid := func() RawObservation {
		node := func() contracts.UINode {
			return contracts.UINode{NodeID: "a", Visible: func() *bool { v := true; return &v }(), Bounds: []int64{0, 0, 4, 8}}
		}
		capture, err := json.Marshal(map[string]any{"method": "android-ax-bookends-v1", "source": map[string]any{"journalInstanceId": "journal", "controllerBinding": "controller"}, "peerTree": []contracts.UINode{node()}})
		if err != nil {
			t.Fatal(err)
		}
		return RawObservation{Capture: capture, TreeStructure: "hierarchical", Screenshot: pngData.Bytes(), ProviderInstance: "p", Epoch: "1", CaptureSeq: "1", AppContext: "app", Viewport: map[string]any{"physicalSize": []int{4, 8}, "logicalSize": []int{2, 4}, "orientation": "portrait", "transform": []int{2, 0, 0, 2, 0, 0}}, Tree: []contracts.UINode{node()}}
	}
	if err := ValidateObservation(valid(), device); err != nil {
		t.Fatal(err)
	}
	flat := valid()
	flat.TreeStructure = "flat"
	if err := ValidateObservation(flat, device); err != nil {
		t.Fatal("flat global nodes rejected", err)
	}
	// Optional empty children have one canonical wire meaning; known false
	// fields below must still remain distinct from unknown fields.
	emptyChildren := valid()
	emptyChildren.Tree[0].Children = []contracts.UINode{}
	if err := ValidateObservation(emptyChildren, device); err != nil {
		t.Fatal("empty optional children changed wire facts", err)
	}
	for name, mutate := range map[string]func(map[string]any){
		"unknown method":         func(c map[string]any) { c["method"] = "bookends" },
		"foreign platform":       func(c map[string]any) { c["method"] = "ios-xctest-bookends-v1" },
		"missing peer":           func(c map[string]any) { delete(c, "peerTree") },
		"null peer":              func(c map[string]any) { c["peerTree"] = nil },
		"unknown fact":           func(c map[string]any) { c["stable"] = true },
		"missing source":         func(c map[string]any) { delete(c, "source") },
		"different journal":      func(c map[string]any) { c["source"].(map[string]any)["journalInstanceId"] = "other" },
		"different binding":      func(c map[string]any) { c["source"].(map[string]any)["controllerBinding"] = "other" },
		"unknown source fact":    func(c map[string]any) { c["source"].(map[string]any)["nonce"] = "invented" },
		"peer text":              func(c map[string]any) { c["peerTree"].([]any)[0].(map[string]any)["text"] = "other" },
		"peer sensitivity":       func(c map[string]any) { c["peerTree"].([]any)[0].(map[string]any)["sensitive"] = true },
		"peer geometry":          func(c map[string]any) { c["peerTree"].([]any)[0].(map[string]any)["bounds"] = []int{0, 0, 5, 8} },
		"known false vs unknown": func(c map[string]any) { c["peerTree"].([]any)[0].(map[string]any)["checked"] = false },
	} {
		t.Run("capture/"+name, func(t *testing.T) {
			o := valid()
			var capture map[string]any
			if err := json.Unmarshal(o.Capture, &capture); err != nil {
				t.Fatal(err)
			}
			mutate(capture)
			o.Capture, _ = json.Marshal(capture)
			if err := ValidateObservation(o, device); err == nil {
				t.Fatal("invalid native capture accepted")
			}
		})
	}
	for platform, method := range map[string]string{"android": "android-ax-bookends-v1", "ios": "ios-xctest-bookends-v1", "harmony": "harmony-uitest-bookends-v1"} {
		o, d := valid(), device
		d.Platform = platform
		var capture map[string]any
		_ = json.Unmarshal(o.Capture, &capture)
		capture["method"] = method
		o.Capture, _ = json.Marshal(capture)
		if err := ValidateObservation(o, d); err != nil {
			t.Fatal("valid pinned platform method rejected", platform, err)
		}
	}
	for name, mutate := range map[string]func(*RawObservation){
		"missing structure": func(o *RawObservation) { o.TreeStructure = "" },
		"unknown structure": func(o *RawObservation) { o.TreeStructure = "inferred" },
		"flat with descendants": func(o *RawObservation) {
			o.TreeStructure = "flat"
			child := o.Tree[0]
			child.NodeID = "child"
			o.Tree[0].Children = []contracts.UINode{child}
		},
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
