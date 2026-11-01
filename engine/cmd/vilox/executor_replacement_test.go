package main

import (
	"dev.vilox/engine/internal/contracts"
	"testing"
)

func TestExecutorReplacementCatalogAndCertainty(t *testing.T) {
	for _, method := range []string{"device.executorReplacement.plan", "device.executorReplacement.execute", "device.executorReplacement.get"} {
		info, ok := contracts.Methods[method]
		if !ok || info.MCP != "" || info.Scope != "policy.admin" {
			t.Fatal(method, info)
		}
		if info.Human != (method == "device.executorReplacement.execute") {
			t.Fatal(method, "human boundary", info)
		}
	}
	for state, expected := range map[string]int{"completed": 0, "failed": 1, "unknown": 2, "uninstalling": 2, "retired": 2, "preparing": 2} {
		raw := []byte(`{"replacementId":"original","state":"` + state + `"}`)
		if got := appOperationExit("device.executorReplacement.execute", raw); got != expected {
			t.Fatal(state, got, expected)
		}
	}
	method, params, err := catalogInvocation([]string{"agent", "replace", "--replacement-id", "original"})
	if err != nil || method != "device.executorReplacement.execute" || params["replacementId"] != "original" {
		t.Fatal(method, params, err)
	}
}
