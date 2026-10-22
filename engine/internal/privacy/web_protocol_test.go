package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func webPrivacyContext(t *testing.T) *Context {
	t.Helper()
	keys := NewMemoryKeys()
	w := workspacePolicy("web-privacy")
	w.Policy["secretRefs"] = []string{"keychain:vilox/token", "keychain:vilox/numeric", "keychain:vilox/rootkind", "keychain:vilox/selectorkind"}
	for key, value := range map[string]string{"token": "web-secret-4826", "numeric": "7", "rootkind": "frame", "selectorkind": "text"} {
		if err := keys.Set("secret/"+key, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	pc, err := New(keys).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	return pc
}

func TestTypedWebInspectionRetainsOnlyControlFactsAndMasksSensitiveValues(t *testing.T) {
	pc := webPrivacyContext(t)
	secret := "web-secret-4826"
	value := secret
	inspection := contracts.WebInspection{Binding: contracts.WebBinding{ContextID: secret, DeviceID: secret, App: "dev.vilox.demo", TargetID: secret, URL: "https://example.test/?token=" + secret, DocumentID: secret, Epoch: secret, ProviderInstance: secret, NativeObservationID: secret,
		RootPath: []contracts.WebRoot{{Kind: "frame", Selector: "[data-token='" + secret + "']", ExpectedURL: "https://example.test/?token=" + secret}}}, CaptureID: secret, Complete: true, Total: 7, EvidenceRef: secret,
		Elements: []contracts.WebElement{{NodeID: secret, ID: "public-id", Tag: "input", Text: "otherwise-public-label", TextComplete: true, Value: &value, ValueAvailable: true, Enabled: true, Visible: true, Editable: true, Bounds: contracts.WebBox{X: 7, Y: 7, Width: 7, Height: 7}}}}
	redacted := pc.RedactValue(inspection).(map[string]any)
	for _, key := range []string{"captureId", "evidenceRef"} {
		if redacted[key] != secret {
			t.Fatal("opaque Engine identity corrupted", key, redacted[key])
		}
	}
	if redacted["total"] != int64(7) || redacted["complete"] != true {
		t.Fatal("inspection control facts redacted", redacted)
	}
	binding := redacted["binding"].(map[string]any)
	if binding["contextId"] != secret || binding["documentId"] != secret || strings.Contains(binding["url"].(string), secret) {
		t.Fatal("binding mixed opaque identities with business URL", binding)
	}
	root := binding["rootPath"].([]any)[0].(map[string]any)
	if root["kind"] != "frame" || strings.Contains(root["selector"].(string), secret) || strings.Contains(root["expectedUrl"].(string), secret) {
		t.Fatal("root selection strings bypassed normal redaction", root)
	}
	element := redacted["elements"].([]any)[0].(map[string]any)
	if element["nodeId"] != secret || element["sensitive"] != true || element["text"] != "[masked]" || element["valueAvailable"] != false {
		t.Fatal("known secret in value did not protect the complete field", element)
	}
	if _, leaked := element["value"]; leaked {
		t.Fatal("sensitive original value retained")
	}
	geometry := element["bounds"].(map[string]any)
	if geometry["x"] != float64(7) || geometry["y"] != float64(7) || geometry["width"] != float64(7) || geometry["height"] != float64(7) {
		t.Fatal("typed finite geometry collided with a numeric secret", geometry)
	}
}

func TestTypedWebSelectorsDoNotExemptBusinessSelectionStrings(t *testing.T) {
	pc := webPrivacyContext(t)
	index := int64(7)
	selector := contracts.WebSelector{Steps: []contracts.WebSelectorStep{{Kind: "text", Value: "web-secret-4826", Name: "web-secret-4826", Index: &index, Exact: true, IncludeHidden: true}}}
	redacted := pc.RedactValue(selector).(map[string]any)
	step := redacted["steps"].([]any)[0].(map[string]any)
	encodedIndex, _ := json.Marshal(step["index"])
	if step["kind"] != "text" || string(encodedIndex) != "7" || step["exact"] != true || step["includeHidden"] != true || step["value"] != "[redacted]" || step["name"] != "[redacted]" {
		t.Fatal("typed selector control and business values were mixed", step)
	}
	spoof := pc.RedactValue(map[string]any{"captureId": "web-secret-4826", "kind": "text", "bounds": map[string]any{"x": 7}}).(map[string]any)
	if spoof["captureId"] != "[redacted]" || spoof["kind"] != "[redacted]" || spoof["bounds"].(map[string]any)["x"] == 7 {
		t.Fatal("untyped business map spoofed protocol exemptions", spoof)
	}
	invalidGeometry := pc.RedactValue(contracts.WebBox{X: math.NaN(), Y: 0, Width: 1, Height: 1}).(map[string]any)
	if invalidGeometry["x"] != "[unavailable]" {
		t.Fatal("nonfinite geometry received a technical exemption", invalidGeometry)
	}
	if err := contracts.Validate("WebBox", map[string]any{"x": "web-secret-4826", "y": 0, "width": 1, "height": 1}); err == nil {
		t.Fatal("string geometry admitted by the canonical contract")
	}
}

func TestWebPasswordUnavailableAndPolicySelectedValuesAreNeverReadable(t *testing.T) {
	pc := webPrivacyContext(t)
	value := "ordinary-ui-value"
	for _, element := range []contracts.WebElement{
		{NodeID: "n", Text: "password-label", Sensitive: true, Value: &value, ValueAvailable: true},
		{NodeID: "n", Text: "unavailable-value-label", Value: &value, ValueAvailable: false},
	} {
		redacted := pc.RedactValue(element).(map[string]any)
		if _, exists := redacted["value"]; exists || redacted["valueAvailable"] != false {
			t.Fatal("non-readable DOM field exposed a value", redacted)
		}
	}
	w := workspacePolicy("selector-web")
	w.Privacy["sensitiveSelectors"] = []any{map[string]any{"id": "protected-field"}}
	policy, err := New(NewMemoryKeys()).ForWorkspace(w)
	if err != nil {
		t.Fatal(err)
	}
	redacted := policy.RedactValue(contracts.WebElement{NodeID: "n", ID: "protected-field", Text: "ordinary-label", Value: &value, ValueAvailable: true}).(map[string]any)
	if redacted["sensitive"] != true || redacted["text"] != "[masked]" || redacted["valueAvailable"] != false {
		t.Fatal("workspace sensitivity selector did not cover Web values", redacted)
	}
	if _, exists := redacted["value"]; exists {
		t.Fatal("workspace-selected original value retained")
	}
	public := policy.RedactValue(contracts.WebElement{NodeID: "n", ID: "ordinary-field", Value: &value, ValueAvailable: true}).(map[string]any)
	if public["value"] != value || public["valueAvailable"] != true {
		t.Fatal("ordinary readable DOM value was removed", public)
	}
}
