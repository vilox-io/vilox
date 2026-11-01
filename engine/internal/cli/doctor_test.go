package cli

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

func TestDoctorReportsObservedStateAndPropagatesSetupErrors(t *testing.T) {
	setupError := &client.CallError{
		Request:    client.RequestReference{Method: "device.preparations", WorkspaceID: "ws", Dispatch: client.ResponseReceived},
		APIError:   contracts.APIError{Code: "PREPARATION_UNAVAILABLE", Message: "Original preparation remains unknown", Data: map[string]any{"preparationId": "original-preparation"}},
		HTTPStatus: 503,
	}
	var calls []string
	c := callFunc(func(_ context.Context, method, workspace string, params map[string]any) (json.RawMessage, error) {
		if contracts.Methods[method].Mutates || contracts.Validate("method:"+method, params) != nil {
			t.Fatal("invalid or mutating diagnostic call", method, params)
		}
		calls = append(calls, method)
		switch method {
		case "engine.status":
			if workspace != "" {
				t.Fatal(workspace)
			}
			return json.RawMessage(`{"runtimeId":"original-runtime","phase":"ready"}`), nil
		case "device.list":
			if workspace != "ws" || params["refresh"] != true {
				t.Fatal(workspace, params)
			}
			return json.RawMessage(`[{"deviceId":"ios","platformIdentityRef":"original-platform","sessionId":"original-session","activeInputId":"original-input","fenced":true,"readiness":{"native":{"status":"unavailable","checkedAt":"actual-time","basis":"original-basis"}}}]`), nil
		case "device.readiness":
			if workspace != "ws" || params["deviceId"] != "ios" {
				t.Fatal(workspace, params)
			}
			return json.RawMessage(`{"deviceId":"ios","platformIdentityRef":"original-platform","sessionId":"original-session","activeInputId":"original-input","fenced":true,"readiness":{"native":{"status":"unavailable","checkedAt":"actual-time","basis":"original-basis"}}}`), nil
		case "device.preparations":
			if workspace != "ws" || params["deviceId"] != "ios" {
				t.Fatal(workspace, params)
			}
			return nil, setupError
		}
		t.Fatal(method)
		return nil, nil
	})
	d, err := Diagnose(context.Background(), c, "ws")
	if !errors.Is(err, setupError) || d.Status != "partial" || len(d.Devices) != 1 || len(d.DeviceChecks) != 1 || len(d.Suggestions) != 2 || len(d.Errors) != 1 {
		t.Fatal(d, err, calls)
	}
	if !reflect.DeepEqual(calls, []string{"engine.status", "device.list", "device.readiness", "device.preparations"}) {
		t.Fatal(calls)
	}
	check := d.DeviceChecks[0]
	if check.DeviceID != "ios" || check.PlatformIdentityRef != "original-platform" || check.Readiness == nil || !reflect.DeepEqual(*check.Readiness, d.Devices[0]) || check.Preparations != nil {
		t.Fatal(check)
	}
	if d.Errors[0].RPC != setupError || d.Errors[0].Code != "PREPARATION_UNAVAILABLE" || d.Errors[0].DeviceID != "ios" {
		t.Fatal(d.Errors)
	}
}

func TestDoctorStopsBeforeDevicesAfterEngineOrInventoryFailure(t *testing.T) {
	for _, method := range []string{"engine.status", "device.list"} {
		t.Run(method, func(t *testing.T) {
			original := errors.New("ORIGINAL_FAILURE: exact diagnostic")
			var calls []string
			c := callFunc(func(_ context.Context, m, _ string, _ map[string]any) (json.RawMessage, error) {
				calls = append(calls, m)
				if m == method {
					return nil, original
				}
				return json.RawMessage(`{"runtimeId":"engine"}`), nil
			})
			d, err := Diagnose(context.Background(), c, "ws")
			if !errors.Is(err, original) || d.Status != "failed" || len(d.Errors) != 1 || d.Errors[0].Method != method || len(d.DeviceChecks) != 0 {
				t.Fatal(d, err)
			}
			want := []string{"engine.status"}
			if method == "device.list" {
				want = append(want, method)
				if string(d.Engine) != `{"runtimeId":"engine"}` {
					t.Fatal(d.Engine)
				}
			}
			if !reflect.DeepEqual(calls, want) {
				t.Fatal(calls)
			}
		})
	}
}

func TestDoctorRejectsUnknownInventoryAndWrongReadinessIdentity(t *testing.T) {
	for _, inventory := range []string{`null`, `{}`, `[{"platformIdentityRef":"missing-id"}]`, `[{"deviceId":"exact"}]`} {
		t.Run(inventory, func(t *testing.T) {
			var calls []string
			c := callFunc(func(_ context.Context, method, _ string, params map[string]any) (json.RawMessage, error) {
				calls = append(calls, method)
				switch method {
				case "engine.status":
					return json.RawMessage(`{"phase":"ready"}`), nil
				case "device.list":
					return json.RawMessage(inventory), nil
				case "device.readiness":
					if params["deviceId"] != "exact" {
						t.Fatal(params)
					}
					return json.RawMessage(`{"deviceId":"another-device"}`), nil
				case "device.preparations":
					return json.RawMessage(`[]`), nil
				}
				t.Fatal(method)
				return nil, nil
			})
			d, err := Diagnose(context.Background(), c, "ws")
			if err == nil || len(d.Errors) != 1 || d.Errors[0].Code != "DEVICE_RESPONSE_INVALID" {
				t.Fatal(d, err)
			}
			if inventory == `[{"deviceId":"exact"}]` {
				if len(calls) != 4 || d.DeviceChecks[0].Readiness != nil || d.Errors[0].DeviceID != "exact" || string(d.DeviceChecks[0].Preparations) != `[]` {
					t.Fatal(d, calls)
				}
			} else if len(calls) != 2 {
				t.Fatal("queried an invented identity", calls)
			}
		})
	}
}

func TestDoctorWithoutWorkspaceKeepsOtherReadsAndReportsPreparationScope(t *testing.T) {
	var calls []string
	c := callFunc(func(_ context.Context, method, workspace string, _ map[string]any) (json.RawMessage, error) {
		calls = append(calls, method)
		if workspace != "" {
			t.Fatal(workspace)
		}
		switch method {
		case "engine.status":
			return json.RawMessage(`{"phase":"ready"}`), nil
		case "device.list":
			return json.RawMessage(`[{"deviceId":"one"},{"deviceId":"two"}]`), nil
		case "device.readiness":
			id := "one"
			if len(calls) == 4 {
				id = "two"
			}
			return json.RawMessage(`{"deviceId":"` + id + `"}`), nil
		}
		t.Fatal("scope-invalid or mutating call", method)
		return nil, nil
	})
	d, err := Diagnose(context.Background(), c, "")
	if err == nil || d.Status != "partial" || len(d.Errors) != 2 || len(d.DeviceChecks) != 2 || len(calls) != 4 {
		t.Fatal(d, err, calls)
	}
	for _, failure := range d.Errors {
		if failure.Method != "device.preparations" || failure.Code != "WORKSPACE_REQUIRED" || failure.RPC != nil {
			t.Fatal(failure)
		}
	}
}

func TestDoctorAlreadyCancelledMakesNoRPC(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d, err := Diagnose(ctx, callFunc(func(context.Context, string, string, map[string]any) (json.RawMessage, error) {
		t.Fatal("called Engine after cancellation")
		return nil, nil
	}), "ws")
	if !errors.Is(err, context.Canceled) || d.Status != "cancelled" || len(d.Errors) != 1 || d.Errors[0].Method != "engine.status" {
		t.Fatal(d, err)
	}
}

func TestDoctorEmptyInventoryDoesNotIssueUnscopedPreparationQuery(t *testing.T) {
	var calls []string
	c := callFunc(func(_ context.Context, method, _ string, _ map[string]any) (json.RawMessage, error) {
		calls = append(calls, method)
		switch method {
		case "engine.status":
			return json.RawMessage(`{"phase":"ready"}`), nil
		case "device.list":
			return json.RawMessage(`[]`), nil
		default:
			t.Fatal("queried a device outside the empty inventory", method)
			return nil, nil
		}
	})
	d, err := Diagnose(context.Background(), c, "ws")
	if err != nil || d.Status != "complete" || len(d.Errors) != 0 || len(d.Devices) != 0 || len(d.DeviceChecks) != 0 || len(d.Suggestions) != 1 || !reflect.DeepEqual(calls, []string{"engine.status", "device.list"}) {
		t.Fatal(d, err, calls)
	}
}
