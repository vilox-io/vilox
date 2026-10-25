package contracts

import (
	"encoding/json"
	"testing"
)

// These are the cross-language boundary cases that used to be represented by
// hand-written worker and network DTOs. They deliberately validate the same
// JSON document the HTTP server receives.
func TestProtocolContractsCoverAttemptAndNetworkLifecycles(t *testing.T) {
	cases := []struct {
		name   string
		method string
		value  map[string]any
	}{
		{"hold observe", "manual.observe", map[string]any{"holdId": "hold-1"}},
		{"admitted input", "manual.input", map[string]any{"holdId": "hold-1", "operationId": "input-1", "operation": "tap", "params": map[string]any{"app": "dev.vilox.fixture", "selector": map[string]any{"id": "login"}}}},
		{"execution reset", "device.resetExecution", map[string]any{"deviceId": "device-1"}},
		{"network CAS", "network.apply", map[string]any{"sessionIds": []any{"session-1", "session-2"}, "expectedGenerations": map[string]any{"session-1": "3", "session-2": "7"}, "revision": "review-current"}},
		{"attempt tap", "attempt.op", map[string]any{"attemptId": "attempt-1", "operation": "tap", "params": map[string]any{"inputId": "input-1", "selector": map[string]any{"nodeId": "login"}}}},
		{"attempt agent query", "attempt.op", map[string]any{"attemptId": "attempt-1", "operation": "agent.query", "params": map[string]any{"instruction": "read the badge", "schema": map[string]any{"type": "object"}, "projection": "tree"}}},
		{"attempt agent watch", "attempt.op", map[string]any{"attemptId": "attempt-1", "operation": "agent.watch", "params": map[string]any{"instruction": "watch the badge", "schema": map[string]any{"type": "boolean"}, "projection": "pixels"}}},
		{"attempt text read", "attempt.op", map[string]any{"attemptId": "attempt-1", "operation": "agent.readText", "params": map[string]any{"observationId": "obs-1", "bounds": []int{0, 0, 100, 50}}}},
		{"attempt drag", "attempt.op", map[string]any{"attemptId": "a", "operation": "drag", "params": map[string]any{"inputId": "i", "from": []int{1, 2}, "to": []int{3, 4}}}},
		{"attempt pinch", "attempt.op", map[string]any{"attemptId": "a", "operation": "pinch", "params": map[string]any{"inputId": "i", "center": []int{100, 100}, "scale": 1.5}}},
		{"attempt background", "attempt.op", map[string]any{"attemptId": "a", "operation": "background", "params": map[string]any{"inputId": "i", "durationMs": 1000}}},
		{"element screenshot", "attempt.op", map[string]any{"attemptId": "a", "operation": "artifact.screenshot", "params": map[string]any{"selector": map[string]any{"id": "input"}}}},
		{"author attachment", "attempt.op", map[string]any{"attemptId": "a", "operation": "artifact.attach", "params": map[string]any{"name": "capture", "contentType": "text/plain", "text": "diagnostic"}}},
		{"semantic reviewer", "attempt.op", map[string]any{"attemptId": "a", "operation": "agent.check", "params": map[string]any{"obligationId": "review", "expectation": "the page matches the requirement"}}},
		{"DOM bind", "attempt.op", map[string]any{"attemptId": "a", "operation": "web.bind", "params": map[string]any{"url": "https://example.test/"}}},
		{"session proxy endpoint", "attempt.op", map[string]any{"attemptId": "a", "operation": "net.proxy", "params": map[string]any{}}},
		{"attempt UI check", "attempt.op", map[string]any{"attemptId": "attempt-1", "operation": "check.ui", "params": map[string]any{"obligationId": "badge", "selector": map[string]any{"id": "badge"}, "matcher": "visible"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := Validate("method:"+tc.method, tc.value); err != nil {
				t.Fatalf("%s rejected by shared schema: %v", tc.method, err)
			}
		})
	}
	if err := Validate("method:attempt.op", map[string]any{"attemptId": "a", "operation": "tap", "params": map[string]any{"selector": map[string]any{"id": "x"}}}); err == nil {
		t.Fatal("attempt operation without input identity was accepted")
	}
	if err := Validate("method:network.apply", map[string]any{"sessionIds": []any{"session-1"}, "expectedGenerations": map[string]any{}, "revision": "review-1"}); err != nil {
		t.Fatalf("reviewed rule set should remain a valid CAS application: %v", err)
	}
	if err := Validate("method:network.apply", map[string]any{"sessionIds": []any{"session-1"}, "expectedGenerations": map[string]any{"session-1": "1"}, "rules": []any{}}); err == nil {
		t.Fatal("unreviewed rules accepted by the final application contract")
	}
}

func TestPerceptionRequestsRequireTheirDeclaredProjection(t *testing.T) {
	for _, operation := range []string{"agent.query", "agent.watch"} {
		params := map[string]any{"instruction": "read the current UI", "schema": map[string]any{"type": "string"}}
		request := map[string]any{"attemptId": "attempt-1", "operation": operation, "params": params}
		if err := Validate("method:attempt.op", request); err == nil {
			t.Fatal("missing projection was accepted", operation)
		}
		for _, projection := range []string{"tree", "pixels", "combined"} {
			params["projection"] = projection
			if err := Validate("method:attempt.op", request); err != nil {
				t.Fatal(operation, projection, err)
			}
		}
		params["projection"] = "auto"
		if err := Validate("method:attempt.op", request); err == nil {
			t.Fatal("invented projection was accepted", operation)
		}
	}
}

func TestGeneratedNetworkSessionRoundTripsWithoutSecondDTO(t *testing.T) {
	wire := []byte(`{"sessionId":"s","workspaceId":"w","deviceId":"d","generation":"2","state":"active","address":"127.0.0.1:1","sourceAddress":"127.0.0.1","rules":[]}`)
	var session NetworkSession
	if err := json.Unmarshal(wire, &session); err != nil {
		t.Fatal(err)
	}
	if session.SessionID != "s" || session.Generation != "2" {
		t.Fatalf("generated session lost wire identity: %+v", session)
	}
	encoded, err := json.Marshal(session)
	if err != nil || len(encoded) == 0 {
		t.Fatalf("generated session did not marshal: %v", err)
	}
}
