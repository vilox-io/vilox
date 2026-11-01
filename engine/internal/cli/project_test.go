package cli

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestProjectUsesDeclaredTargetsOrExplicitSubsetWithoutWorkspaceAliases(t *testing.T) {
	if _, err := ParseTest([]string{"test.vilox.ts", "--project", "named", "--device", "second"}); err != nil {
		t.Fatal(err)
	}
	for _, devices := range [][]string{nil, {"second"}} {
		options, err := ParseTest([]string{"test.vilox.ts", "--project", "named"})
		if err != nil {
			t.Fatal(err)
		}
		options.Devices = devices
		calls := []string{}
		caller := callFunc(func(_ context.Context, method, _ string, params map[string]any) (json.RawMessage, error) {
			calls = append(calls, method)
			switch method {
			case "case.collect":
				if params["project"] != "named" {
					t.Fatal(params)
				}
				return json.RawMessage(`{"definitionHash":"project-hash","config":{"selectedProject":{"name":"named","platform":"android","deviceIds":["first","second"]}}}`), nil
			case "case.freeze":
				return json.RawMessage(`{"definitionHash":"project-hash"}`), nil
			case "run.start":
				expected := devices
				if expected == nil {
					expected = []string{"first", "second"}
				}
				if !reflect.DeepEqual(params["deviceIds"], expected) || params["project"] != nil || params["config"] != nil {
					t.Fatal(params)
				}
				return json.RawMessage(`{"runId":"run"}`), nil
			default:
				t.Fatalf("unexpected project alias lookup: %s", method)
				return nil, nil
			}
		})
		if _, err = StartTest(context.Background(), caller, "workspace", options); err != nil || !reflect.DeepEqual(calls, []string{"case.collect", "case.freeze", "run.start"}) {
			t.Fatal(calls, err)
		}
	}
}

func TestInvalidProjectTargetStopsBeforeFreezeAndRun(t *testing.T) {
	for _, test := range []struct {
		name, selected string
		devices        []string
	}{
		{"explicit target required", `{"name":"named","platform":"android"}`, nil},
		{"foreign target", `{"name":"named","platform":"android","deviceIds":["allowed"]}`, []string{"foreign"}},
		{"wrong selection", `{"name":"different","platform":"android","deviceIds":["allowed"]}`, nil},
		{"no selection", `null`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			caller := callFunc(func(_ context.Context, method, _ string, _ map[string]any) (json.RawMessage, error) {
				calls++
				if method != "case.collect" {
					t.Fatal("invalid project caused an effect", method)
				}
				return json.RawMessage(`{"definitionHash":"hash","config":{"selectedProject":` + test.selected + `}}`), nil
			})
			_, err := StartTest(context.Background(), caller, "workspace", TestOptions{Files: []string{"test.vilox.ts"}, Project: "named", Devices: test.devices})
			if err == nil || calls != 1 {
				t.Fatal(err, calls)
			}
		})
	}
}

func TestPlatformProjectUsesOnlyTheExplicitCallerDevice(t *testing.T) {
	caller := callFunc(func(_ context.Context, method, _ string, params map[string]any) (json.RawMessage, error) {
		switch method {
		case "case.collect":
			return json.RawMessage(`{"definitionHash":"hash","config":{"selectedProject":{"name":"platform-only","platform":"android"}}}`), nil
		case "case.freeze":
			return json.RawMessage(`{"definitionHash":"hash"}`), nil
		case "run.start":
			if !reflect.DeepEqual(params["deviceIds"], []string{"explicit"}) {
				t.Fatal(params)
			}
			return json.RawMessage(`{"runId":"run"}`), nil
		default:
			t.Fatal(method)
			return nil, nil
		}
	})
	if _, err := StartTest(context.Background(), caller, "workspace", TestOptions{Files: []string{"test.vilox.ts"}, Project: "platform-only", Devices: []string{"explicit"}}); err != nil {
		t.Fatal(err)
	}
}

func TestProjectCollectionFailureNeverReadsWorkspaceDeviceAliases(t *testing.T) {
	expected := errors.New("PROJECT_NOT_FOUND")
	calls := 0
	caller := callFunc(func(_ context.Context, method, _ string, _ map[string]any) (json.RawMessage, error) {
		calls++
		if method != "case.collect" {
			t.Fatal(method)
		}
		return nil, expected
	})
	_, err := StartTest(context.Background(), caller, "workspace", TestOptions{Files: []string{"test.vilox.ts"}, Project: "android"})
	if !errors.Is(err, expected) || calls != 1 {
		t.Fatal(err, calls)
	}
}
