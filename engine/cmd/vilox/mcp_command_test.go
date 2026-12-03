package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/mcpserver"
)

func TestMCPCLICommandsMatchMCPTools(t *testing.T) {
	commands := mcpCLICommands()
	if len(commands) != 14 {
		t.Fatalf("CLI exposes %d MCP commands, want 14", len(commands))
	}
	got := make([]string, 0, len(commands))
	for _, command := range commands {
		got = append(got, command.Tool)
		if command.Description == "" {
			t.Fatalf("%s has no description", command.Command)
		}
		wantName := strings.ReplaceAll(strings.TrimPrefix(command.Tool, "vilox_"), "_", "-")
		if command.Command != wantName {
			t.Fatalf("tool %s maps to command %s, want %s", command.Tool, command.Command, wantName)
		}
	}
	want := mcpserver.ToolNames()
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("CLI tools = %v, MCP tools = %v", got, want)
	}
}

type mcpCLITransport func(*http.Request) (*http.Response, error)

func (transport mcpCLITransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestMCPCLIDevicesJSONPassthrough(t *testing.T) {
	var received contracts.APIRequest
	fake := &client.Client{HTTP: &http.Client{Transport: mcpCLITransport(func(request *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &received); err != nil {
			return nil, err
		}
		result := `[{"deviceId":"fake-device"}]`
		if received.Method == "studio.status" {
			result = `{"protocolVersion":"` + contracts.ProtocolVersion + `","schemaHash":"` + contracts.SchemaHash + `"}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"result":` + result + `,"asOf":"2026-12-03T00:00:00Z"}`)),
		}, nil
	})}}
	bootstrap := func(context.Context) (*client.Client, error) { return fake, nil }
	var output bytes.Buffer
	exit := executeMCPCLI(context.Background(), bootstrap, "", "vilox_devices", []string{"--json", `{"action":"list","params":{"refresh":true}}`}, &output)
	if exit != 0 {
		t.Fatalf("exit = %d, output = %s", exit, output.String())
	}
	if received.Method != "device.list" || received.Params["refresh"] != true || received.WorkspaceID != "" {
		t.Fatalf("Engine request = %+v", received)
	}
	var devices []map[string]any
	if err := json.Unmarshal(output.Bytes(), &devices); err != nil {
		t.Fatalf("output is not JSON: %v: %s", err, output.String())
	}
	if len(devices) != 1 || devices[0]["deviceId"] != "fake-device" {
		t.Fatalf("devices = %#v", devices)
	}
}
