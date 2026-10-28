package api

import (
	"context"
	"dev.vilox/engine/internal/appsource"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
	"dev.vilox/engine/internal/store"
)

type managementAPIProvider struct {
	providers.Provider
	sourceRoot string
}

func (*managementAPIProvider) Platform() string { return "android" }
func (*managementAPIProvider) Apps(context.Context, contracts.Device) (contracts.AppInventory, error) {
	return contracts.AppInventory{DeviceID: "device", Apps: []contracts.InstalledApp{{AppID: "example.app"}}, Complete: true, Scope: "installed", Source: "test-management-port", ObservedAt: store.Now()}, nil
}
func (*managementAPIProvider) AppArtifactIdentity(context.Context, contracts.Device, string) (string, error) {
	panic("unexpected install")
}
func (*managementAPIProvider) ExecuteApp(context.Context, contracts.Device, providers.AppRequest, providers.AppCommands) (string, error) {
	panic("API must not execute management inline")
}
func (p *managementAPIProvider) calls() int {
	raw, _ := os.ReadFile(filepath.Join(p.sourceRoot, "effects"))
	return strings.Count(string(raw), "effect\n")
}

func TestAPIAppSourceProcess(t *testing.T) {
	index := -1
	for n, arg := range os.Args {
		if arg == "--internal-app-source" {
			index = n
			break
		}
	}
	if index < 0 {
		return
	}
	dir := os.Args[index+1]
	err := appsource.Run(dir, 3, func(ctx context.Context, s appsource.Spec, c providers.AppCommands) (string, error) {
		raw, err := c.Run(ctx, providers.Command{Tool: "/bin/sh", Args: []string{"-c", `printf 'effect\n' >> "$1/effects"; printf complete`, "api-app-test", filepath.Dir(dir)}})
		if err != nil {
			return "", err
		}
		if string(raw) != "complete" {
			return "", errors.New("UNCONFIRMED")
		}
		return "original-management-tool-result", nil
	})
	if err != nil {
		os.Exit(21)
	}
	os.Exit(0)
}

func TestDeviceOnlyMCPManagesAppWithoutTestWorkspaceAndCannotEscapeScope(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("source identity requires macOS libproc")
	}
	s, _ := testAPI(t)
	ctx := context.Background()
	p := &managementAPIProvider{}
	s.Authority = authority.New(s.Store, nil, []providers.Provider{p})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p.sourceRoot = filepath.Join(s.Store.Root, "app-sources")
	s.Authority.AppSources = appsource.New(p.sourceRoot, exe, "-test.run=TestAPIAppSourceProcess", "--")
	if err := s.Store.Put(ctx, "device", "device", "", contracts.Device{DeviceID: "device", Platform: "android", PlatformIdentityRef: "android:serial", Kind: "physical", Epoch: "epoch"}); err != nil {
		t.Fatal(err)
	}
	bootstrap, err := s.Auth.Client(ctx, "bootstrap", "mcp-bootstrap", []string{"view", "bootstrap.mcp"})
	if err != nil {
		t.Fatal(err)
	}
	status, response := request(t, s, bootstrap, "auth.delegateDevice", "", client.RequestID(), map[string]any{})
	raw, _ := json.Marshal(response.Result)
	var delegated struct{ Token string }
	if status != 200 || json.Unmarshal(raw, &delegated) != nil || delegated.Token == "" {
		t.Fatal(status, response)
	}
	params := map[string]any{"deviceId": "device", "appId": "example.app"}
	id := client.RequestID()
	status, response = request(t, s, delegated.Token, "device.app.launch", "", id, params)
	var operation contracts.AppOperation
	raw, _ = json.Marshal(response.Result)
	if status != 200 || response.Error.Code != "" || json.Unmarshal(raw, &operation) != nil || operation.State != "settled_ok" {
		t.Fatal(status, response)
	}
	_, again := request(t, s, delegated.Token, "device.app.launch", "", id, params)
	if again.Error.Code != "" || p.calls() != 1 {
		t.Fatal("RPC redispatched", again, p.calls())
	}
	for _, call := range []struct {
		method, workspace string
		params            map[string]any
	}{
		{"workspace.list", "", map[string]any{}},
		{"run.list", "", map[string]any{}},
		{"network.status", "", map[string]any{}},
		{"device.app.list", "project", map[string]any{"deviceId": "device"}},
		{"auth.delegateDevice", "", map[string]any{}},
	} {
		status, result := request(t, s, delegated.Token, call.method, call.workspace, client.RequestID(), call.params)
		if status != 403 || result.Error.Code != "MCP_DEVICE_SCOPE_REQUIRED" {
			t.Fatal(call.method, status, result.Error)
		}
	}
	status, result := request(t, s, delegated.Token, "device.operation.get", "", "", map[string]any{"operationId": operation.OperationID})
	if status != 200 || result.Error.Code != "" {
		t.Fatal(status, result.Error)
	}
	status, result = request(t, s, delegated.Token, "device.app.recovery.plan", "", "", map[string]any{"operationId": operation.OperationID})
	var plan contracts.AppRecoveryPlan
	raw, _ = json.Marshal(result.Result)
	if status != 200 || result.Error.Code != "" || json.Unmarshal(raw, &plan) != nil || plan.Status != "already_closed" {
		t.Fatal(status, result)
	}
	status, result = request(t, s, delegated.Token, "device.app.reconcile", "", client.RequestID(), map[string]any{"operationId": operation.OperationID})
	var reconciled contracts.AppOperation
	raw, _ = json.Marshal(result.Result)
	if status != 200 || result.Error.Code != "" || json.Unmarshal(raw, &reconciled) != nil || reconciled.ReceiptID != operation.ReceiptID || p.calls() != 1 {
		t.Fatal(status, result)
	}
	status, result = request(t, s, delegated.Token, "device.app.recovery.execute", "", client.RequestID(), map[string]any{"planId": plan.PlanID})
	if status != 403 || result.Error.Code != "HUMAN_REQUIRED" || p.calls() != 1 {
		t.Fatal("retirement escaped human boundary", status, result)
	}
	status, result = request(t, s, delegated.Token, "device.app.releaseUnknown", "", client.RequestID(), map[string]any{"operationId": operation.OperationID})
	if status != 403 || result.Error.Code != "HUMAN_REQUIRED" || p.calls() != 1 {
		t.Fatal("manual release escaped human boundary", status, result)
	}
	if s.Orchestrator != nil {
		t.Fatal("test runtime unexpectedly created")
	}
}

func TestAppOperationFailureKeepsDurableLocator(t *testing.T) {
	s, _ := testAPI(t)
	response := s.response(nil, &appOperationError{operationID: "app_id", state: "dispatching"})
	data, ok := response.Error.Data.(map[string]any)
	if response.Error.Code != "APP_OPERATION_RESULT_UNCONFIRMED" || !ok || data["operationId"] != "app_id" || data["state"] != "dispatching" {
		t.Fatal(response)
	}
}

func TestAppAdmissionRejectionIsExplicitAndDoesNotInventAnOperation(t *testing.T) {
	s, _ := testAPI(t)
	s.Authority = authority.New(s.Store, nil, nil)
	ctx := context.Background()
	// The authority rejects before creating an execution source/operation.
	if err := s.Store.Put(ctx, "device", "device", "", contracts.Device{DeviceID: "device", Platform: "android"}); err != nil {
		t.Fatal(err)
	}
	value, err := s.appOperation(ctx, authz.Principal{ID: "operator"}, contracts.APIRequest{Method: "device.app.launch", RequestID: "original", Params: map[string]any{"deviceId": "device", "appId": "example.app"}})
	response := s.response(value, err)
	data, ok := response.Error.Data.(map[string]any)
	if response.Error.Code != "APP_EXECUTION_SOURCE_UNAVAILABLE" || !ok || data["appAdmission"] != "rejected_before_effect" || data["operationId"] != nil {
		t.Fatal("admission rejection lost its boundary", response)
	}
	for _, err := range []error{errors.New("connection lost"), &appOperationError{operationID: "original", state: "unconfirmed"}} {
		response := s.response(nil, err)
		if data, _ := response.Error.Data.(map[string]any); data["appAdmission"] != nil {
			t.Fatal("unknown execution was marked as rejected", response)
		}
	}
}
