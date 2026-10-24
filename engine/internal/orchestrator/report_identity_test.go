package orchestrator

import (
	"bytes"
	"context"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/digest"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestCurrentReportPreservesNativeCausalIdentityAndOriginalBusinessValues(t *testing.T) {
	o, _ := boundaryOrchestrator(t)
	payload := map[string]any{"workspaceId": "w", "run": contracts.Run{RunID: "run_1234", WorkspaceID: "w", SealedAt: "2026-10-19T00:00:00Z"}, "nativeScope": map[string]any{"runId": "run_1234", "workspaceId": "w", "holds": []any{map[string]any{"holdId": "hold_1234", "deviceId": "device_1234", "epoch": "1234"}}}, "nativeInputs": []contracts.NativeInput{{InputID: "input_1234", DeviceID: "device_1234", OwnerID: "run_1234", Epoch: "1234", Payload: map[string]any{"businessOTP": "1234"}}}, "nativeInputOrigins": []any{map[string]any{"inputId": "input_1234", "runId": "run_1234", "holdId": "hold_1234", "deviceId": "device_1234", "purpose": "reset"}}, "retryLinks": []any{map[string]any{"attemptId": "attempt_1234", "previousAttemptId": "attempt_before_1234", "resetInputId": "input_1234", "testId": "test_1234", "deviceId": "device_1234"}}, "note": "OTP1234"}
	raw, _ := json.Marshal(payload)
	envelope := map[string]any{"workspaceId": "w", "manifestHash": digest.Hash(raw), "sealedPayloadBase64": base64.StdEncoding.EncodeToString(raw)}
	if err := o.Store.Put(context.Background(), "report", "run_1234", "w", envelope); err != nil {
		t.Fatal(err)
	}
	view, err := o.Report(context.Background(), "w", "run_1234")
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := base64.StdEncoding.DecodeString(view["sealedPayloadBase64"].(string))
	if !bytes.Equal(sealed, raw) || digest.Hash(sealed) != view["manifestHash"] {
		t.Fatal("derived seal differs")
	}
	for _, want := range []string{`"runId":"run_1234"`, `"epoch":"1234"`, `"inputId":"input_1234"`, `"resetInputId":"input_1234"`, `"previousAttemptId":"attempt_before_1234"`} {
		if !strings.Contains(string(sealed), want) {
			t.Fatal("native relation identity changed", want, string(sealed))
		}
	}
	if !strings.Contains(string(sealed), `"businessOTP":"1234"`) || !strings.Contains(string(sealed), `"note":"OTP1234"`) {
		t.Fatal("original business value changed", string(sealed))
	}
}
