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

func workspacePolicy(id string) contracts.Workspace {
	return contracts.Workspace{WorkspaceID: id, Apps: map[string]string{"android": "dev.vilox.fixture"}, Policy: map[string]any{"modelEgress": "masked-only"}, Privacy: map[string]any{}}
}

func TestWorkspaceContextLoadsCurrentRefsWithoutSecretWarmup(t *testing.T) {
	keys := NewMemoryKeys()
	secret := `context-only-quote"and\slash-4826`
	_ = keys.Set("secret/token", []byte(secret))
	w := workspacePolicy("w")
	w.Policy["secretRefs"] = []string{"keychain:vilox/token"}
	p := New(keys)
	pc, err := p.ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	raw := pc.RedactValue(map[string]any{"label": "prefix " + secret + " suffix"}).(map[string]any)["label"].(string)
	if strings.Contains(raw, secret) || raw != "prefix [redacted] suffix" {
		t.Fatal("registered secret was not redacted")
	}
	// A fresh host loads the same refs and produces the same policy identity.
	fresh, err := New(keys).ForWorkspace(w)
	if err != nil || fresh.Fingerprint() != pc.Fingerprint() {
		t.Fatal("context identity changed on restart", err)
	}
	if fresh.HasSecret(secret) != true {
		t.Fatal("fresh context did not load Keychain ref")
	}
}

func TestWorkspaceSecretRotationAndIsolation(t *testing.T) {
	keys := NewMemoryKeys()
	p := New(keys)
	_ = keys.Set("secret/token", []byte("old-isolated-secret-2961"))
	w := workspacePolicy("one")
	w.Policy["secretRefs"] = []any{"keychain:vilox/token"}
	first, err := p.ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	_ = keys.Set("secret/token", []byte("new-isolated-secret-9267"))
	second, err := p.ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	if second.Fingerprint() == first.Fingerprint() {
		t.Fatal("rotation did not invalidate masking proof")
	}
	redacted := string(second.Redact([]byte("old-isolated-secret-2961 new-isolated-secret-9267")))
	if strings.Contains(redacted, "isolated-secret") {
		t.Fatal("rotation values escaped redaction")
	}
	other, err := p.ForWorkspace(workspacePolicy("two"))
	if err != nil {
		t.Fatal(err)
	}
	if string(other.Redact([]byte("new-isolated-secret-9267"))) != "new-isolated-secret-9267" {
		t.Fatal("another workspace's private dictionary was reused")
	}
}

func TestWorkspaceContextFailsClosedOnDeniedKeysAndInvalidDeclarations(t *testing.T) {
	w := workspacePolicy("w")
	w.Policy["secretRefs"] = []any{"keychain:vilox/token"}
	if _, err := New(deniedKeys{}).ForWorkspace(w); err == nil {
		t.Fatal("Keychain denial bypassed")
	}
	for name, change := range map[string]func(*contracts.Workspace){
		"secret type":      func(w *contracts.Workspace) { w.Policy["secretRefs"] = []any{true} },
		"secret namespace": func(w *contracts.Workspace) { w.Policy["secretRefs"] = []string{"keychain:vilox/../outside"} },
		"egress type":      func(w *contracts.Workspace) { w.Policy["modelEgress"] = true },
		"egress mode":      func(w *contracts.Workspace) { w.Policy["modelEgress"] = "allow-any" },
		"selector": func(w *contracts.Workspace) {
			w.Privacy["sensitiveSelectors"] = []any{map[string]any{"contains": "secret"}}
		},
		"header":                func(w *contracts.Workspace) { w.Privacy["sensitiveHeaders"] = []string{"X-Token\nInjected"} },
		"unknown privacy field": func(w *contracts.Workspace) { w.Privacy["sensitveSelectors"] = []any{} },
	} {
		t.Run(name, func(t *testing.T) {
			w := workspacePolicy("w")
			change(&w)
			if _, err := New(NewMemoryKeys()).ForWorkspace(w); err == nil {
				t.Fatal("invalid privacy declaration accepted")
			}
		})
	}
}

func TestKnownSecretInNonSecureNodeMasksItsPixelsAndTree(t *testing.T) {
	keys := NewMemoryKeys()
	_ = keys.Set("secret/token", []byte("visible-known-token-4791"))
	w := workspacePolicy("w")
	w.Policy["secretRefs"] = []string{"keychain:vilox/token"}
	pc, err := New(keys).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			img.Set(x, y, color.White)
		}
	}
	var encoded bytes.Buffer
	_ = png.Encode(&encoded, img)
	nodes := []contracts.UINode{{NodeID: "1", ID: "ordinary-label", Text: "visible-known-token-4791", Bounds: []int64{2, 2, 10, 10}, Children: []contracts.UINode{}}}
	capture, err := pc.MaskCapture(nodes, nodes, encoded.Bytes(), true, "android", "dev.vilox.fixture", "1")
	if err != nil {
		t.Fatal(err)
	}
	if capture.Mask() != "masked" || !capture.ModelAllowed() {
		t.Fatal("valid capture unavailable")
	}
	tree, _ := capture.Bytes("tree")
	if bytes.Contains(tree, []byte("visible-known-token-4791")) {
		t.Fatal("tree retained known plaintext")
	}
	shot, _ := capture.Bytes("screenshot")
	masked, _, err := image.Decode(bytes.NewReader(shot))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := masked.At(3, 3).RGBA()
	if r != 0 || g != 0 || b != 0 {
		t.Fatal("known label's pixels were not masked")
	}
	// A forbidden selector is evaluated on the source tree before masking text.
	w.Privacy["forbiddenModelSelectors"] = []any{map[string]any{"text": "visible-known-token-4791"}}
	restricted, err := New(keys).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := restricted.MaskCapture(nodes, nodes, encoded.Bytes(), true, "android", "dev.vilox.fixture", "2")
	if err != nil || blocked.ModelAllowed() {
		t.Fatal("masked text hid forbidden source selector", err)
	}
}

func TestWorkspaceHeaderPolicyHandlesCaseAndJSONHeaderMaps(t *testing.T) {
	w := workspacePolicy("w")
	w.Privacy["sensitiveHeaders"] = []string{"X-Private-Account"}
	pc, err := New(NewMemoryKeys()).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	if pc.Header("x-private-ACCOUNT", "fake-account-1538") != "[redacted]" || pc.Header("Authorization", "Bearer fake") != "[redacted]" {
		t.Fatal("sensitive header escaped")
	}
	value := pc.RedactValue(map[string]any{"requestHeaders": map[string]any{"X-Private-Account": "fake-account-1538", "User-Agent": "fake-agent"}, "responseHeaders": map[string]any{"x-private-account": []string{"first", "second"}}}).(map[string]any)
	request := value["requestHeaders"].(map[string]any)
	if request["X-Private-Account"] != "[redacted]" || request["User-Agent"] != "fake-agent" {
		t.Fatal("header maps not processed")
	}
	if value["responseHeaders"].(map[string]any)["x-private-account"] != "[redacted]" {
		t.Fatal("multi-value private header retained")
	}
}

func TestNumericOTPRedactsBusinessDataWithoutCorruptingTypedIdentities(t *testing.T) {
	keys := NewMemoryKeys()
	_ = keys.Set("secret/otp", []byte("123456"))
	w := workspacePolicy("w")
	w.Policy["secretRefs"] = []string{"keychain:vilox/otp"}
	pc, err := New(keys).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	data := pc.RedactValue(map[string]any{"otp": 123456, "epoch": 123456, "inputId": "value123456", "hash": "123456", "scientific": json.Number("1.23456e5")}).(map[string]any)
	for _, key := range []string{"otp", "epoch", "scientific", "hash"} {
		if data[key] != "[redacted]" {
			t.Fatal("business value escaped under a protocol-like key", key, data[key])
		}
	}
	if data["inputId"] != "value[redacted]" {
		t.Fatal("untrusted ID-looking field bypassed privacy")
	}
	obs := contracts.Observation{ObsID: "obs_123456", Epoch: "123456", CaptureSeq: "123456", Tree: []contracts.UINode{{NodeID: "123456:0", ID: "field123456", Text: "123456", Bounds: []int64{1, 1, 2, 2}}}}
	obs.InputStateHash = strings.Repeat("123456ab", 8)
	obs.PrivacyFingerprint = strings.Repeat("ab123456", 8)
	obs.Origin = contracts.ObservationOrigin{HoldID: "hold_123456", ConnectionHash: strings.Repeat("123456ab", 8)}
	redacted := pc.RedactValue(obs).(map[string]any)
	if redacted["epoch"] != "123456" || redacted["captureSeq"] != "123456" || redacted["inputStateHash"] != obs.InputStateHash || redacted["privacyFingerprint"] != obs.PrivacyFingerprint {
		t.Fatal("typed capture identity was changed")
	}
	origin := redacted["origin"].(map[string]any)
	if origin["holdId"] != obs.Origin.HoldID || origin["connectionHash"] != obs.Origin.ConnectionHash {
		t.Fatal("typed capture source was changed", origin)
	}
	businessOrigin := pc.RedactValue(map[string]any{"origin": map[string]any{"holdId": "hold_123456", "connectionHash": obs.Origin.ConnectionHash}}).(map[string]any)["origin"].(map[string]any)
	if businessOrigin["holdId"] != "hold_[redacted]" || businessOrigin["connectionHash"] == obs.Origin.ConnectionHash {
		t.Fatal("untyped business origin gained a control exemption", businessOrigin)
	}
	node := redacted["tree"].([]any)[0].(map[string]any)
	if node["nodeId"] != "123456:0" || node["id"] != "field[redacted]" || node["text"] != "[masked]" {
		t.Fatal("node content was not separated from its capture-local reference")
	}
	if bytes.Contains(pc.Redact([]byte(`{"otp":123456.0,"value":1.23456e5}`)), []byte("123456")) {
		t.Fatal("numeric JSON representation escaped")
	}
}

func TestNumericSecretsCannotChangeObservationControlGeometry(t *testing.T) {
	keys := NewMemoryKeys()
	_ = keys.Set("secret/otp", []byte("1"))
	w := workspacePolicy("w")
	w.Policy["secretRefs"] = []string{"keychain:vilox/otp"}
	pc, err := New(keys).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	viewport := map[string]any{"orientation": "portrait", "physicalSize": []int{100, 200}, "logicalSize": []int{100, 200}, "transform": []int{1, 0, 0, 1, 0, 0}, "extra": "private1"}
	value := pc.RedactValue(contracts.Observation{Viewport: viewport}).(map[string]any)["viewport"].(map[string]any)
	for _, name := range []string{"physicalSize", "logicalSize", "transform"} {
		before, _ := json.Marshal(viewport[name])
		after, _ := json.Marshal(value[name])
		if !bytes.Equal(before, after) {
			t.Fatal("typed control geometry was corrupted", name, string(after))
		}
	}
	if value["extra"] != "private[redacted]" {
		t.Fatal("arbitrary viewport extension bypassed redaction")
	}
	business := pc.RedactValue(map[string]any{"viewport": map[string]any{"transform": []int{1, 0, 0, 1, 0, 0}}})
	raw, _ := json.Marshal(business)
	if !bytes.Contains(raw, []byte("[redacted]")) {
		t.Fatal("business map acquired a control-geometry exemption")
	}
}
