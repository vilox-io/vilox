package orchestrator

import (
	"encoding/json"
	"testing"
)

func TestAuthorFailuresRetainOnlyValidatedStructuredFacts(t *testing.T) {
	valid := map[string]any{"stage": "afterEach", "index": json.Number("2"), "code": "FIXTURE_CLEANUP_UNRESOLVED"}
	failures, err := authorFailures(map[string]any{"failures": []any{valid}})
	if err != nil || len(failures) != 1 || failures[0].Index != 2 || failures[0].Code != "FIXTURE_CLEANUP_UNRESOLVED" {
		t.Fatal(failures, err)
	}
	for _, code := range []string{"ACTIONABILITY_TIMEOUT", "NATIVE_INPUT_ERROR", "INPUT_REJECTED", "WEB_WAIT_ABORTED"} {
		valid["code"] = code
		failures, err := authorFailures(map[string]any{"failures": []any{valid}})
		if err != nil || len(failures) != 1 || failures[0].Code != code {
			t.Fatal("controlled SDK failure lost at the Engine boundary", code, failures, err)
		}
	}
	valid["message"], valid["stack"], valid["causeCode"] = "actual author error", "Error at search.vilox.ts:12", "NETWORK_REQUEST_NOT_FOUND"
	if failures, err := authorFailures(map[string]any{"failures": []any{valid}}); err != nil || len(failures) != 1 || failures[0].Message != valid["message"] || failures[0].Stack != valid["stack"] || failures[0].CauseCode != valid["causeCode"] {
		t.Fatal("typed author diagnostics were lost", failures, err)
	}
	for _, raw := range []any{"private diagnostic text", []any{map[string]any{"stage": "body", "index": 0, "code": "OPERATION_FAILED", "raw": "unstructured diagnostic"}}, []any{map[string]any{"stage": "body", "index": 0, "code": "OPERATION_FAILED", "message": []any{"invalid type"}}}, []any{map[string]any{"stage": "body", "index": -1, "code": "OPERATION_FAILED"}}, []any{map[string]any{"stage": "untrusted", "index": 0, "code": "OPERATION_FAILED"}}} {
		if value, err := authorFailures(map[string]any{"failures": raw}); err == nil || value != nil {
			t.Fatal("unstructured author diagnostic accepted", value, err)
		}
	}
	tooMany := make([]any, 1025)
	for i := range tooMany {
		tooMany[i] = valid
	}
	if _, err := authorFailures(map[string]any{"failures": tooMany}); err == nil {
		t.Fatal("author failure count unbounded")
	}
}
