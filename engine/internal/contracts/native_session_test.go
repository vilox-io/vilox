package contracts

import "testing"

func TestNativeSessionContractsExcludeRemovedExecutionProofs(t *testing.T) {
	command := func() map[string]any {
		return map[string]any{"protocolVersion": ProtocolVersion, "requestId": "request", "sessionId": "session", "sequence": "1", "operation": "launch", "params": map[string]any{"app": "dev.vilox.demo"}}
	}
	if err := Validate("NativeCommand", command()); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"inputId", "payloadHash", "controllerBinding", "epoch", "providerInstance", "journalInstanceId", "acknowledgedSequence", "protectedInput"} {
		value := command()
		value[field] = "removed"
		if Validate("NativeCommand", value) == nil {
			t.Fatal("removed field accepted", field)
		}
	}
	for _, sequence := range []any{"0", "01", "-1", "1.0", "1e2", "99999999999999999999", 1} {
		value := command()
		value["sequence"] = sequence
		if Validate("NativeCommand", value) == nil {
			t.Fatal("invalid sequence accepted", sequence)
		}
	}
	legacy := command()
	legacy["protocolVersion"] = "1.0.0"
	if Validate("NativeCommand", legacy) == nil {
		t.Fatal("old native protocol accepted")
	}
	hello := map[string]any{"protocolVersion": ProtocolVersion, "deviceId": "device", "platform": "ios", "session": map[string]any{"sessionId": "session", "state": "idle"}, "capabilities": map[string]any{}}
	if err := Validate("NativeHello", hello); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"device", "schemaHash", "sourceHash", "journal"} {
		value := map[string]any{}
		for k, v := range hello {
			value[k] = v
		}
		value[field] = "removed"
		if Validate("NativeHello", value) == nil {
			t.Fatal("old hello field accepted", field)
		}
	}
	for _, method := range []string{"device.recoverBoot", "device.planRuntimeRecovery", "device.recoverRuntime"} {
		if MethodSchema(method) != nil {
			t.Fatal("removed recovery method advertised", method)
		}
	}
}

func TestInputReconcileAcceptsOnlyTheOriginalInputIdentity(t *testing.T) {
	if err := Validate("method:input.reconcile", map[string]any{"inputId": "original-action", "waitMs": 0}); err != nil {
		t.Fatal(err)
	}
	for _, value := range []map[string]any{
		{}, {"inputId": ""}, {"inputId": "original-action", "action": "tap"},
		{"inputId": "original-action", "replay": true}, {"inputId": "original-action", "waitMs": -1},
	} {
		if Validate("method:input.reconcile", value) == nil {
			t.Fatal("reconciliation accepted a mutation or invalid identity", value)
		}
	}
}

func TestNativeExecutionReplyIsACallOutcomeWithoutTestVerdict(t *testing.T) {
	for _, status := range []string{"completed", "failed", "rejected", "interrupted"} {
		value := map[string]any{"requestId": "request", "sessionId": "session", "status": status}
		if err := Validate("NativeExecutionReply", value); err != nil {
			t.Fatal(status, err)
		}
		value["verdict"] = "pass"
		if Validate("NativeExecutionReply", value) == nil {
			t.Fatal("test verdict entered native reply", status)
		}
	}
	for _, state := range []string{"idle", "running", "stopping", "stopped", "restart_required"} {
		if err := Validate("NativeExecutionStatus", map[string]any{"sessionId": "session", "state": state}); err != nil {
			t.Fatal(state, err)
		}
	}
	for _, state := range []string{"idle", "running"} {
		if Validate("NativeSessionStopResult", map[string]any{"sessionId": "session", "state": state}) == nil {
			t.Fatal("stop acknowledgement invented terminal state", state)
		}
	}
}
