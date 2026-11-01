package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	productcli "dev.vilox/engine/internal/cli"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

// This subprocess invokes the same command body as the public doctor branch.
// Its socket is an isolated HTTP/UDS fixture, never the shared runtime registry.
func TestDoctorCLIProcessHelper(t *testing.T) {
	socket := os.Getenv("VILOX_DOCTOR_TEST_SOCKET")
	if socket == "" {
		return
	}
	c := client.New(socket, "")
	code := doctorCommand(context.Background(), c, "doctor-workspace", os.Stdout, os.Stderr)
	c.HTTP.CloseIdleConnections()
	os.Exit(code)
}

func doctorProtocolRequest(t *testing.T, r *http.Request) (contracts.APIRequest, error) {
	t.Helper()
	var request contracts.APIRequest
	if r.Method != http.MethodPost || r.URL.Path != "/rpc" {
		return request, errors.New("unexpected HTTP path or method")
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		return request, err
	}
	if err := contracts.Validate("method:"+request.Method, request.Params); err != nil {
		return request, err
	}
	info, exists := contracts.Methods[request.Method]
	if !exists || info.Mutates || request.RequestID != "" {
		return request, errors.New("doctor attempted a mutation")
	}
	if request.Method == "engine.status" {
		if request.WorkspaceID != "" {
			return request, errors.New("Engine status was workspace-scoped")
		}
	} else if request.WorkspaceID != "doctor-workspace" {
		return request, errors.New("wrong workspace")
	}
	return request, nil
}

func doctorFixtureResult(t *testing.T, request contracts.APIRequest) any {
	t.Helper()
	id, _ := request.Params["deviceId"].(string)
	switch request.Method {
	case "engine.status":
		return map[string]any{"runtimeId": "exact-runtime", "phase": "ready"}
	case "device.list":
		if request.Params["refresh"] != true {
			t.Error("doctor did not request authoritative inventory refresh")
		}
		return []any{
			map[string]any{"deviceId": "device/α", "platformIdentityRef": "original-platform-a", "platform": "android", "fenced": true, "sessionId": "unknown-session", "activeInputId": "unknown-input", "readiness": map[string]any{"native": map[string]any{"status": "unavailable", "basis": "native_quarantine", "checkedAt": "original-time"}}},
			map[string]any{"deviceId": "device:β", "platformIdentityRef": "original-platform-b", "platform": "ios", "fenced": false},
		}
	case "device.readiness":
		if id != "device/α" && id != "device:β" {
			t.Error("readiness used an invented identity", id)
		}
		if id == "device/α" {
			return map[string]any{"deviceId": id, "platformIdentityRef": "original-platform-a", "fenced": true, "sessionId": "unknown-session", "activeInputId": "unknown-input", "readiness": map[string]any{"native": map[string]any{"status": "unavailable", "basis": "native_quarantine", "checkedAt": "original-time"}}}
		}
		return map[string]any{"deviceId": id, "platformIdentityRef": "original-platform-b", "readiness": map[string]any{"native": map[string]any{"status": "ready", "checkedAt": "reported-time", "basis": "existing-session"}}}
	case "device.preparations":
		if id != "device/α" && id != "device:β" {
			t.Error("preparations used an invented identity", id)
		}
		return []any{map[string]any{"deviceId": id, "preparationId": "original-preparation:" + id, "state": "unknown", "keepFenced": true, "resources": []any{map[string]any{"resourceId": "original-resource", "status": "unknown"}}}}
	default:
		t.Error("doctor attempted an unapproved operation", request.Method)
		return nil
	}
}

func TestDoctorCLIOverUDSPreservesPartialReportAndExactErrors(t *testing.T) {
	for _, failMethod := range []string{"device.readiness", "device.preparations", "both", ""} {
		name := failMethod
		if name == "" {
			name = "complete_quarantine_report"
		}
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var calls []string
			c := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
				request, err := doctorProtocolRequest(t, r)
				if err != nil {
					t.Error(err)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": contracts.APIError{Code: "INVALID_METHOD_PARAMETERS", Message: err.Error()}})
					return
				}
				id, _ := request.Params["deviceId"].(string)
				mu.Lock()
				calls = append(calls, request.Method+":"+id)
				mu.Unlock()
				if id == "device/α" && (request.Method == failMethod || failMethod == "both" && (request.Method == "device.readiness" || request.Method == "device.preparations")) {
					w.WriteHeader(http.StatusConflict)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": contracts.APIError{Code: "NATIVE_SESSION_UNKNOWN", Message: "Original native session remains unresolved", Data: map[string]any{"sessionId": "unknown-session", "inputId": "unknown-input"}}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": doctorFixtureResult(t, request)})
			})
			command := exec.Command(os.Args[0], "-test.run=^TestDoctorCLIProcessHelper$")
			command.Env = append(os.Environ(), "VILOX_DOCTOR_TEST_SOCKET="+c.Socket)
			var output, diagnostic bytes.Buffer
			command.Stdout, command.Stderr = &output, &diagnostic
			err := command.Run()
			code := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				code = exit.ExitCode()
			}
			var result productcli.Diagnosis
			if contracts.DecodeJSON(output.Bytes(), &result) != nil || len(result.Devices) != 2 || len(result.DeviceChecks) != 2 || string(result.Engine) != `{"phase":"ready","runtimeId":"exact-runtime"}` {
				t.Fatal(output.String(), diagnostic.String(), code)
			}
			if result.Devices[0].DeviceID != "device/α" || result.Devices[0].SessionID != "unknown-session" || result.Devices[0].ActiveInputID != "unknown-input" || !result.Devices[0].Fenced || result.Devices[0].Readiness["native"].CheckedAt != "original-time" || result.DeviceChecks[0].PlatformIdentityRef != "original-platform-a" {
				t.Fatal("lost original inventory/quarantine facts", result)
			}
			if result.DeviceChecks[1].Readiness == nil || result.DeviceChecks[1].Readiness.DeviceID != "device:β" || !strings.Contains(string(result.DeviceChecks[1].Preparations), "original-preparation:device:β") {
				t.Fatal("one unavailable endpoint suppressed the other", result)
			}
			if failMethod == "" {
				if code != 0 || result.Status != "complete" || len(result.Errors) != 0 || diagnostic.Len() != 0 || len(result.Suggestions) != 2 {
					t.Fatal(code, result, diagnostic.String())
				}
			} else {
				wantCount, wantMethod := 1, failMethod
				if failMethod == "both" {
					wantCount, wantMethod = 2, "device.readiness"
				}
				if code != 69 || result.Status != "partial" || len(result.Errors) != wantCount || result.Errors[0].Method != wantMethod || result.Errors[0].DeviceID != "device/α" {
					t.Fatal(code, result, diagnostic.String())
				}
				failure := result.Errors[0]
				if failure.RPC == nil || failure.RPC.Request.Method != wantMethod || failure.RPC.Request.WorkspaceID != "doctor-workspace" || failure.RPC.Request.Dispatch != client.ResponseReceived || failure.RPC.HTTPStatus != http.StatusConflict || failure.RPC.APIError.Code != "NATIVE_SESSION_UNKNOWN" {
					t.Fatal("lost original public RPC identity/error", failure)
				}
				var stderr callErrorView
				if contracts.DecodeJSON(diagnostic.Bytes(), &stderr) != nil || stderr.CallError == nil || stderr.Request.Method != wantMethod || stderr.APIError.Code != "NATIVE_SESSION_UNKNOWN" || stderr.APIError.Data.(map[string]any)["inputId"] != "unknown-input" || len(stderr.Related) != wantCount-1 {
					t.Fatal(diagnostic.String())
				}
				if failMethod == "both" && (result.Errors[1].Method != "device.preparations" || stderr.Related[0].Request.Method != "device.preparations") {
					t.Fatal("lost the second failure", result.Errors, diagnostic.String())
				}
			}
			mu.Lock()
			got := append([]string{}, calls...)
			mu.Unlock()
			want := []string{"engine.status:", "device.list:", "device.readiness:device/α", "device.preparations:device/α", "device.readiness:device:β", "device.preparations:device:β"}
			if !reflect.DeepEqual(got, want) {
				t.Fatal("invalid/mutating/repeated/missing diagnostic requests", got)
			}
		})
	}
}

func TestDoctorCLIEngineAndInventoryErrorsRemainDistinctOverUDS(t *testing.T) {
	for _, failedMethod := range []string{"engine.status", "device.list"} {
		t.Run(failedMethod, func(t *testing.T) {
			var mu sync.Mutex
			var calls []string
			c := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
				request, err := doctorProtocolRequest(t, r)
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				calls = append(calls, request.Method)
				mu.Unlock()
				if request.Method == failedMethod {
					_ = json.NewEncoder(w).Encode(map[string]any{"error": contracts.APIError{Code: "ORIGINAL_DIAGNOSTIC_FAILURE", Message: "Original read error"}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": doctorFixtureResult(t, request)})
			})
			var output, diagnostic bytes.Buffer
			code := doctorCommand(context.Background(), c, "doctor-workspace", &output, &diagnostic)
			var result productcli.Diagnosis
			if contracts.DecodeJSON(output.Bytes(), &result) != nil || code != 69 || result.Status != "failed" || len(result.Errors) != 1 || result.Errors[0].Method != failedMethod || result.Errors[0].DeviceID != "" || len(result.DeviceChecks) != 0 {
				t.Fatal(code, output.String(), diagnostic.String())
			}
			mu.Lock()
			got := append([]string{}, calls...)
			mu.Unlock()
			want := []string{"engine.status"}
			if failedMethod == "device.list" {
				want = append(want, failedMethod)
				if len(result.Engine) == 0 {
					t.Fatal("inventory failure hid successful Engine read")
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatal(got)
			}
		})
	}
}

func TestDoctorCLICancellationStopsInflightUDSAndLaterDeviceReads(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var calls []string
	c := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
		request, err := doctorProtocolRequest(t, r)
		if err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		calls = append(calls, request.Method)
		mu.Unlock()
		if request.Method == "device.readiness" {
			close(started)
			<-r.Context().Done()
			close(stopped)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": doctorFixtureResult(t, request)})
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output, diagnostic bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- doctorCommand(ctx, c, "doctor-workspace", &output, &diagnostic) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("readiness RPC was not dispatched")
	}
	cancel()
	select {
	case code := <-done:
		var result productcli.Diagnosis
		if code != 130 || contracts.DecodeJSON(output.Bytes(), &result) != nil || result.Status != "cancelled" || len(result.Devices) != 2 || len(result.DeviceChecks) != 1 || len(result.Errors) != 1 || result.Errors[0].Method != "device.readiness" {
			t.Fatal(code, output.String(), diagnostic.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("doctor did not return after cancellation")
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP request context remained active")
	}
	mu.Lock()
	got := append([]string{}, calls...)
	mu.Unlock()
	if !reflect.DeepEqual(got, []string{"engine.status", "device.list", "device.readiness"}) {
		t.Fatal("cancelled diagnostic continued or mutated preparation", got)
	}
}

type doctorFailedOutput struct{}

func (doctorFailedOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestDoctorCLIOutputFailureIsNotReportedAsSuccess(t *testing.T) {
	c := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
		request, err := doctorProtocolRequest(t, r)
		if err != nil {
			t.Error(err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": doctorFixtureResult(t, request)})
	})
	if code := doctorCommand(context.Background(), c, "doctor-workspace", doctorFailedOutput{}, io.Discard); code != 74 {
		t.Fatal(code)
	}
}

func TestDoctorPublicHelpDoesNotAddOldStudioAlias(t *testing.T) {
	for _, args := range [][]string{{"help", "doctor"}, {"studio", "status"}} {
		raw, _ := json.Marshal(append([]string{"--state", t.TempDir()}, args...))
		command := exec.Command(os.Args[0], "-test.run=^TestCLIProductProcessHelper$")
		command.Env = append(os.Environ(), "VILOX_PRODUCT_CLI_ARGS="+string(raw))
		out, err := command.CombinedOutput()
		if args[0] == "help" {
			if err != nil || !bytes.Contains(out, []byte("vilox doctor")) {
				t.Fatal(err, string(out))
			}
		} else {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 64 {
				t.Fatal("introduced an unpublished compatibility alias", err, string(out))
			}
		}
	}
}
