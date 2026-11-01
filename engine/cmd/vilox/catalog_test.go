package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/mcpserver"
)

func TestCatalogAppCommandAndHelpUseExactCanonicalNames(t *testing.T) {
	method, params, err := catalogInvocation([]string{"app", "install", "--device", "device", "--file", "./example.apk"})
	if err != nil || method != "device.app.install" || params["deviceId"] != "device" || !filepath.IsAbs(params["file"].(string)) {
		t.Fatal(method, params, err)
	}
	var out bytes.Buffer
	if code := catalogHelp(&out, []string{"app", "install"}); code != 0 || !strings.Contains(out.String(), "--file <string> (required)") {
		t.Fatal(code, out.String())
	}
	seen := map[string]bool{}
	for method, info := range contracts.Methods {
		if info.CLI == "" {
			continue
		}
		got, count := catalogMethod(strings.Fields(info.CLI))
		if got != method || count == 0 || seen[info.CLI] {
			t.Fatal("ambiguous catalog", method, got)
		}
		seen[info.CLI] = true
		if info.MCP != "" && mcpserver.Resolve(info.MCP, mcpserver.Action(info.MCP, method)) != method {
			t.Fatal("MCP name lost identity", method, info.MCP)
		}
	}
	for _, old := range []string{"device_app_install", "device_launch", "create_fix_brief", "case_planDraft"} {
		if mcpserver.Resolve(old, "install") != "" {
			t.Fatal("compatibility tool accepted", old)
		}
	}
}

func TestCatalogRejectsInvalidParametersBeforeConnecting(t *testing.T) {
	for _, args := range [][]string{
		{"app", "install", "--file", "file.apk"},
		{"app", "install", "--device", "one", "--device", "two", "--file", "file.apk"},
		{"app", "install", "--device", "one", "--params", `{}`},
		{"app", "launch", "--device", "one", "--app", "example.app"},
		{"devices", "--refresh", "untrue"},
		{"app", "launch", "--params", `{"deviceId":"one","appId":"example.app","extra":1}`},
		{"app", "launch", "--params", `null`},
	} {
		if _, _, err := catalogInvocation(args); err == nil {
			t.Fatal("invalid parameters admitted", args)
		}
	}
	if method, params, err := catalogInvocation([]string{"app", "launch", "--params", `{"deviceId":"one","appId":"example.app"}`}); err != nil || method != "device.app.launch" || params["appId"] != "example.app" {
		t.Fatal(method, params, err)
	}
}

func TestAppCLIExitDoesNotTreatUnknownAsSuccess(t *testing.T) {
	for state, want := range map[string]int{"settled_ok": 0, "settled_error": 1, "rejected_before_effect": 1, "unknown": 2, "preparing": 2, "dispatching": 2} {
		if code := appOperationExit("device.app.launch", []byte(`{"operationId":"operation","state":"`+state+`"}`)); code != want {
			t.Fatal(state, code)
		}
	}
	for _, test := range []struct {
		resolution, receipt string
		want                int
	}{{"terminal_ok", "original", 0}, {"terminal_ok", "", 2}, {"terminal_error", "original", 1}, {"not_dispatched", "gate", 1}, {"retired_effects_unknown", "retired", 2}, {"manually_released", "human-decision", 2}, {"unresolved", "", 2}} {
		raw := []byte(`{"operationId":"operation","state":"unknown","resolution":"` + test.resolution + `","receiptId":"` + test.receipt + `"}`)
		if exit := appOperationExit("device.app.reconcile", raw); exit != test.want {
			t.Fatal(test, exit)
		}
	}
}

func TestManualAppReleaseExitReportsReleaseWithoutClaimingAppSuccess(t *testing.T) {
	for _, test := range []struct {
		resolution, receipt string
		want                int
	}{{"manually_released", "human-decision", 0}, {"manually_released", "", 2}, {"unresolved", "", 2}} {
		raw := []byte(`{"operationId":"operation","state":"unknown","resolution":"` + test.resolution + `","receiptId":"` + test.receipt + `"}`)
		if exit := appOperationExit("device.app.releaseUnknown", raw); exit != test.want {
			t.Fatal(test, exit)
		}
		var op contracts.AppOperation
		if err := json.Unmarshal(raw, &op); err != nil || appOperationSucceeded(op) {
			t.Fatal("manual release became App success", op, err)
		}
	}
}

func TestAppRecoveryUsesCanonicalCLIAndMCPNames(t *testing.T) {
	for _, entry := range []struct {
		words       []string
		method, mcp string
	}{{[]string{"app", "recovery", "plan", "--operation-id", "op"}, "device.app.recovery.plan", "vilox_app"}, {[]string{"app", "reconcile", "--operation-id", "op"}, "device.app.reconcile", "vilox_app"}, {[]string{"app", "recovery", "execute", "--plan-id", "plan"}, "device.app.recovery.execute", ""}, {[]string{"app", "release-unknown", "--operation-id", "op"}, "device.app.releaseUnknown", ""}} {
		method, _, err := catalogInvocation(entry.words)
		if err != nil || method != entry.method {
			t.Fatal(entry, method, err)
		}
		var out bytes.Buffer
		if catalogHelp(&out, entry.words[:len(entry.words)-2]) != 0 {
			t.Fatal(out.String())
		}
		if contracts.Methods[method].MCP != entry.mcp || entry.mcp == "" && (!strings.Contains(out.String(), "Requires a human") || mcpserver.Resolve("vilox_app", "recovery.execute") != "") {
			t.Fatal("interactive recovery was exposed as an automated tool", out.String())
		}
	}
}

func TestNetworkRecordingExportDocumentsRequiredNewFile(t *testing.T) {
	var output bytes.Buffer
	if code := catalogHelp(&output, []string{"net", "recording", "export"}); code != 0 || !strings.Contains(output.String(), "--output <new file> (required)") {
		t.Fatal(code, output.String())
	}
}
