package contracts

import "testing"

func TestNativeManualOperationsRetainCallerLifetime(t *testing.T) {
	for _, method := range []string{"manual.wait", "manual.action", "manual.scroll", "manual.collect"} {
		if Methods[method].Lifetime != "caller" {
			t.Fatal("transport replaced the native operation budget", method)
		}
	}
}

func TestNativeOperationBudgetsAcceptCallerLongDeadline(t *testing.T) {
	selector := map[string]any{"id": "target"}
	requests := map[string]map[string]any{
		"AttemptWaitParams":    {"selector": selector, "timeoutMs": 200000},
		"NativeWaitRequest":    {"selector": selector, "timeoutMs": 200000},
		"NativeActionRequest":  {"operationId": "action", "action": "tap", "selector": selector, "timeoutMs": 200000},
		"NativeScrollRequest":  {"operationId": "scroll", "selector": selector, "maxSwipes": 400, "timeoutMs": 200000},
		"NativeCollectRequest": {"operationId": "collect", "rowSelector": selector, "container": selector, "start": selector, "end": selector, "fields": map[string]any{"key": map[string]any{"attribute": "text"}}, "stableKey": "key", "timeoutMs": 200000},
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			if err := Validate(name, request); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNativeActKindsRequireTheirOwnArguments(t *testing.T) {
	for _, value := range []map[string]any{
		{"kind": "pinch", "scale": 1.5, "durationMs": 800},
		{"kind": "setChecked", "checked": false},
		{"kind": "longPress", "durationMs": 1200},
		{"kind": "longPress", "durationMs": 5000},
		{"kind": "doubleTap"},
		{"kind": "type", "text": "", "mode": "replace"},
		{"kind": "scrollUntil", "until": map[string]any{"id": "end"}, "direction": "up", "maxSwipes": 400},
	} {
		if err := Validate("NativeActAction", value); err != nil {
			t.Fatalf("valid action rejected: %v: %v", value, err)
		}
	}
	for _, value := range []map[string]any{
		{"kind": "pinch"}, {"kind": "setChecked"},
		{"kind": "pinch", "scale": 1.5, "durationMs": 2500},
		{"kind": "tap", "checked": false},
		{"kind": "type", "text": "x"},
		{"kind": "doubleTap", "durationMs": 1000},
		{"kind": "swipe", "direction": "up", "to": map[string]any{"point": []int{10, 20}}},
	} {
		if err := Validate("NativeActAction", value); err == nil {
			t.Fatalf("invalid action accepted: %v", value)
		}
	}
}

func TestNativeActReconciliationRequiresRecordedEffectOnlyWhenFinished(t *testing.T) {
	result := map[string]any{"actionId": "action", "sessionId": "session", "effect": "applied", "timing": map[string]any{"resolve": 0, "wait": 0, "act": 0, "verify": 0}}
	for _, status := range []string{"running", "unknown", "finished"} {
		for _, withResult := range []bool{false, true} {
			value := map[string]any{"actionId": "action", "status": status}
			if withResult {
				value["result"] = result
			}
			err := Validate("NativeActQueryResult", value)
			if (err == nil) != (withResult == (status == "finished")) {
				t.Fatalf("status=%s result=%t: %v", status, withResult, err)
			}
		}
	}
	delete(result, "effect")
	if err := Validate("NativeActQueryResult", map[string]any{"actionId": "action", "status": "finished", "result": result}); err == nil {
		t.Fatal("finished reconciliation without an input effect accepted")
	}
}

func TestAtomicNativeInputsRequireAnObservationAndSelectorGuard(t *testing.T) {
	for _, operation := range []string{"longPress", "doubleTap"} {
		params := map[string]any{"app": "dev.vilox.lab", "selector": map[string]any{"id": "target"}}
		if operation == "longPress" {
			params["durationMs"] = 5000
		}
		if err := Validate("input:"+operation, params); err != nil {
			t.Fatal(operation, err)
		}
		attemptParams := map[string]any{"inputId": "input", "selector": map[string]any{"id": "target"}}
		if operation == "longPress" {
			attemptParams["durationMs"] = 5000
		}
		if err := Validate("method:attempt.op", map[string]any{"attemptId": "attempt", "operation": operation, "params": attemptParams}); err != nil {
			t.Fatal("atomic input missing from actual attempt RPC", operation, err)
		}
		if !InputRequiresObservation[operation] {
			t.Fatal("atomic input lost observation binding", operation)
		}
		command := map[string]any{"protocolVersion": "2.0.0", "requestId": "request", "sessionId": "session", "sequence": "1", "operation": operation, "params": params}
		if err := Validate("NativeCommand", command); err == nil {
			t.Fatal("selector-bound atomic input accepted without its target guard", operation)
		}
	}
}
