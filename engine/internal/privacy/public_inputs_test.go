package privacy

import (
	"bytes"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func harmonyPublicWorkspace() contracts.Workspace {
	return contracts.Workspace{WorkspaceID: "public-input-workspace", Apps: map[string]string{"harmony": "dev.vilox.demo"}, Policy: map[string]any{}, Privacy: map[string]any{"publicInputs": []any{map[string]any{"platform": "harmony", "app": "dev.vilox.demo", "ids": []string{"vilox-input"}}}}}
}

func unknownInput() contracts.UINode {
	return contracts.UINode{NodeID: "capture:1", ID: "vilox-input", Class: "TextInput", Package: "dev.vilox.demo", Text: "actual-ui-value", Sensitive: true, InputProtection: "unknown", Bounds: []int64{2, 2, 10, 10}, Children: []contracts.UINode{}}
}

func publicInputCapture(t *testing.T, pc *Context, first, second []contracts.UINode, platform, app string) ([]contracts.UINode, color.Color) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.White)
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	capture, err := pc.MaskCapture(first, second, encoded.Bytes(), true, platform, app, "1")
	if err != nil || capture.Mask() != "masked" {
		t.Fatal("capture did not establish masking", capture, err)
	}
	tree, _ := capture.Bytes("tree")
	var nodes []contracts.UINode
	if err := json.Unmarshal(tree, &nodes); err != nil {
		t.Fatal(err)
	}
	screenshot, _ := capture.Bytes("screenshot")
	masked, _, err := image.Decode(bytes.NewReader(screenshot))
	if err != nil {
		t.Fatal(err)
	}
	return nodes, masked.At(3, 3)
}

func TestDeclaredHarmonyInputReadsActualValueAndKeepsOtherInputsProtected(t *testing.T) {
	w := harmonyPublicWorkspace()
	pc, err := New(NewMemoryKeys()).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	node := unknownInput()
	nodes, pixel := publicInputCapture(t, pc, []contracts.UINode{node}, []contracts.UINode{node}, "harmony", "dev.vilox.demo")
	if nodes[0].Text != node.Text || nodes[0].Sensitive || nodes[0].InputProtection != "public" {
		t.Fatal("explicit field did not preserve actual native value", nodes)
	}
	r, g, b, _ := pixel.RGBA()
	if r != 65535 || g != 65535 || b != 65535 {
		t.Fatal("explicit public field pixels were still hidden")
	}
	if node.InputProtection != "unknown" || !node.Sensitive || node.Text != "actual-ui-value" {
		t.Fatal("masking mutated the original raw frame")
	}
	for name, alter := range map[string]func(*contracts.UINode, *contracts.UINode){
		"protected overrides public declaration": func(a, b *contracts.UINode) {
			a.InputProtection, b.InputProtection = "protected", "protected"
			a.Sensitive, b.Sensitive = false, false
		},
		"protected second frame overrides first": func(a, b *contracts.UINode) { b.InputProtection = "protected" },
		"different node package":                 func(a, b *contracts.UINode) { a.Package, b.Package = "other.app", "other.app" },
		"unlisted complete id":                   func(a, b *contracts.UINode) { a.ID, b.ID = "vilox-input-extra", "vilox-input-extra" },
		"no unknown protection fact":             func(a, b *contracts.UINode) { a.InputProtection, b.InputProtection = "", "" },
		"native cannot self-declare public": func(a, b *contracts.UINode) {
			a.InputProtection, b.InputProtection = "public", "public"
			a.Sensitive, b.Sensitive = false, false
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := unknownInput(), unknownInput()
			alter(&a, &b)
			nodes, pixel := publicInputCapture(t, pc, []contracts.UINode{a}, []contracts.UINode{b}, "harmony", "dev.vilox.demo")
			red, green, blue, _ := pixel.RGBA()
			if nodes[0].Text != "[masked]" || !nodes[0].Sensitive || red != 0 || green != 0 || blue != 0 {
				t.Fatal("public declaration escaped its exact protection boundary", nodes, pixel)
			}
		})
	}
}

func TestDuplicateAndCrossScopeInputIDsRemainMasked(t *testing.T) {
	pc, err := New(NewMemoryKeys()).ForWorkspace(harmonyPublicWorkspace())
	if err != nil {
		t.Fatal(err)
	}
	first, duplicate := unknownInput(), unknownInput()
	duplicate.NodeID = "capture:2"
	duplicates := []contracts.UINode{first, duplicate}
	nodes, _ := publicInputCapture(t, pc, duplicates, duplicates, "harmony", "dev.vilox.demo")
	for _, node := range nodes {
		if node.Text != "[masked]" || !node.Sensitive {
			t.Fatal("duplicate inspector ID authorized multiple components", nodes)
		}
	}
	for _, scope := range [][2]string{{"harmony", "different.app"}, {"android", "dev.vilox.demo"}} {
		nodes, _ := publicInputCapture(t, pc, []contracts.UINode{first}, []contracts.UINode{first}, scope[0], scope[1])
		if nodes[0].Text != "[masked]" || !nodes[0].Sensitive {
			t.Fatal("public ID crossed App/platform", scope, nodes)
		}
	}
}

func TestPublicInputsNeverOverrideRegisteredSecretsOrSensitiveSelectors(t *testing.T) {
	for _, bySecret := range []bool{true, false} {
		keys := NewMemoryKeys()
		w := harmonyPublicWorkspace()
		if bySecret {
			if err := keys.Set("secret/input", []byte("actual-ui-value")); err != nil {
				t.Fatal(err)
			}
			w.Policy["secretRefs"] = []string{"keychain:vilox/input"}
		} else {
			w.Privacy["sensitiveSelectors"] = []any{map[string]any{"id": "vilox-input"}}
		}
		pc, err := New(keys).ForWorkspace(w)
		if err != nil {
			t.Fatal(err)
		}
		node := unknownInput()
		nodes, pixel := publicInputCapture(t, pc, []contracts.UINode{node}, []contracts.UINode{node}, "harmony", "dev.vilox.demo")
		r, g, b, _ := pixel.RGBA()
		if nodes[0].Text != "[masked]" || !nodes[0].Sensitive || r != 0 || g != 0 || b != 0 {
			t.Fatal("public declaration overrode protection", bySecret, nodes, pixel)
		}
	}
}

func TestPublicInputPolicyAndSecretChangesInvalidateCaptureFingerprint(t *testing.T) {
	keys := NewMemoryKeys()
	p := New(keys)
	w := harmonyPublicWorkspace()
	first, err := p.ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	w.Privacy["publicInputs"] = []any{map[string]any{"platform": "harmony", "app": "dev.vilox.demo", "ids": []string{"vilox-input", "second-input"}}}
	second, err := p.ForWorkspace(w)
	if err != nil || second.Fingerprint() == first.Fingerprint() {
		t.Fatal("public input policy reused old capture proof", err)
	}
	if err := keys.Set("secret/new", []byte("public")); err != nil {
		t.Fatal(err)
	}
	w.Policy["secretRefs"] = []string{"keychain:vilox/new"}
	third, err := p.ForWorkspace(w)
	if err != nil || third.Fingerprint() == second.Fingerprint() {
		t.Fatal("secret addition reused old public proof", err)
	}
	node := unknownInput()
	nodes, _ := publicInputCapture(t, third, []contracts.UINode{node}, []contracts.UINode{node}, "harmony", "dev.vilox.demo")
	if nodes[0].InputProtection != "public" || nodes[0].Text != node.Text {
		t.Fatal("secret named public corrupted the validated control enum", nodes)
	}
	w.Privacy["publicInputs"] = []any{map[string]any{"platform": "harmony", "app": "dev.vilox.demo", "ids": []string{"second-input", "vilox-input"}}}
	same, err := p.ForWorkspace(w)
	if err != nil || same.Fingerprint() != third.Fingerprint() {
		t.Fatal("declaration ordering changed semantic fingerprint", err)
	}
}

func TestPublicInputDeclarationsRejectWildcardsWrongScopeAndAmbiguity(t *testing.T) {
	for name, value := range map[string]any{
		"null":                 nil,
		"unsupported platform": []any{map[string]any{"platform": "android", "app": "dev.vilox.demo", "ids": []string{"vilox-input"}}},
		"wrong app":            []any{map[string]any{"platform": "harmony", "app": "other.app", "ids": []string{"vilox-input"}}},
		"wildcard":             []any{map[string]any{"platform": "harmony", "app": "dev.vilox.demo", "ids": []string{"vilox-*"}}},
		"regex field":          []any{map[string]any{"platform": "harmony", "app": "dev.vilox.demo", "ids": []string{"vilox-input"}, "regex": ".*"}},
		"empty ids":            []any{map[string]any{"platform": "harmony", "app": "dev.vilox.demo", "ids": []string{}}},
		"duplicate id":         []any{map[string]any{"platform": "harmony", "app": "dev.vilox.demo", "ids": []string{"vilox-input", "vilox-input"}}},
		"too many ids":         []any{map[string]any{"platform": "harmony", "app": "dev.vilox.demo", "ids": strings.Fields(strings.Repeat("field ", 65))}},
	} {
		t.Run(name, func(t *testing.T) {
			w := harmonyPublicWorkspace()
			w.Privacy["publicInputs"] = value
			if _, err := New(NewMemoryKeys()).ForWorkspace(w); err == nil {
				t.Fatal("invalid public-input policy accepted", value)
			}
		})
	}
}
