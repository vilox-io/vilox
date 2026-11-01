package mcpserver

import (
	"encoding/json"
	"testing"
)

func TestNativeOutcomeNeverReportsUnknownOrNegativeEffectAsToolSuccess(t *testing.T) {
	for _, tc := range []struct {
		method, raw string
		failed      bool
	}{
		{"recording.input", `{"recording":{"state":"recording"},"input":{"inputId":"original","settlement":"settled_ok","execution":{"act":{"effect":"applied"}}}}`, false},
		{"recording.input", `{"recording":{"state":"incomplete"},"input":{"inputId":"original","settlement":"interrupted"}}`, true},
		{"recording.input", `{"recording":{"state":"recording"},"input":{"inputId":"original","settlement":"settled_ok","execution":{"act":{"effect":"unknown"}}}}`, true},
		{"recording.input", `{"recording":{"state":"recording"},"assertion":{"status":"matched"}}`, false},
		{"recording.input", `{"recording":{"state":"recording"},"assertion":{"status":"unverified"}}`, true},
		{"recording.stop", `{"state":"incomplete","errorCode":"RECORDING_EFFECT_UNKNOWN"}`, true},
		{"recording.stop", `{"state":"stopped","draft":{"caseId":"saved"}}`, false},
		{"manual.action", `{"status":"succeeded","act":{"effect":"applied"}}`, false},
		{"manual.action", `{"status":"succeeded","act":{"effect":"unknown"}}`, true},
		{"manual.action", `{"status":"failed","act":{"effect":"not_applied"}}`, true},
		{"manual.wait", `{"status":"noop"}`, false},
		{"manual.scroll", `{"status":"partial"}`, true},
		{"input.reconcile", `{"status":"unknown"}`, true},
		{"input.reconcile", `{"status":"resolved","result":{"effect":"not_applied"}}`, true},
		{"input.reconcile", `{"status":"resolved","result":{"effect":"applied"}}`, false},
	} {
		if got := NativeFailed(tc.method, json.RawMessage(tc.raw)); got != tc.failed {
			t.Fatal(tc, got)
		}
	}
}
