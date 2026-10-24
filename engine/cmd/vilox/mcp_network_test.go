package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

// Exercise stdio -> delegated RPC -> real proxy. No mobile executor, test
// worker or model is installed in this host.
func TestMCPNetworkCaptureMockAndCloseThroughActualToolCalls(t *testing.T) {
	root, _ := testMCPHost(t)
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- serveMCP(input, output, func() (*client.Client, error) { return root, nil }, "")
		output.Close()
	}()
	t.Cleanup(func() {
		writer.Close()
		reader.Close()
		select {
		case code := <-done:
			if code != 0 {
				t.Errorf("MCP exit %d", code)
			}
		case <-time.After(5 * time.Second):
			t.Error("MCP did not stop after EOF")
		}
	})
	decoder := json.NewDecoder(reader)
	id := 0
	call := func(name string, args map[string]any, target any) {
		t.Helper()
		id++
		if _, err := io.WriteString(writer, mcpTool(id, name, args)); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Error  any `json:"error"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := decoder.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if reply.Error != nil || reply.Result.IsError || len(reply.Result.Content) != 1 {
			t.Fatal(name, reply)
		}
		if target != nil {
			if err := json.Unmarshal([]byte(reply.Result.Content[0].Text), target); err != nil {
				t.Fatal(err)
			}
		}
		if name == "vilox_workspace_select" {
			for range 2 {
				var notification map[string]any
				if err := decoder.Decode(&notification); err != nil || notification["id"] != nil || notification["method"] == nil {
					t.Fatal(notification, err)
				}
			}
		}
	}
	call("vilox_workspace_select", map[string]any{"workspaceId": "one"}, nil)
	tool := func(name string, params map[string]any, target any) {
		t.Helper()
		call(name, map[string]any{"params": params}, target)
	}
	var session contracts.NetworkSession
	tool("vilox_network_open", map[string]any{"listenAddress": "127.0.0.1:0", "sourceAddress": "127.0.0.1"}, &session)
	proxyURL, err := url.Parse("http://" + session.Address)
	if err != nil || session.SessionID == "" || session.DeviceID != "" {
		t.Fatal(session, err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "origin:"+r.URL.Path) }))
	defer origin.Close()
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	get := func(want string) {
		t.Helper()
		response, err := httpClient.Get(origin.URL + "/probe")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || string(body) != want {
			t.Fatal(string(body), err)
		}
	}
	get("origin:/probe")
	var revision map[string]any
	tool("vilox_network_rules_save", map[string]any{"rules": []any{map[string]any{"id": "mock", "action": "mock", "state": map[string]any{"sequence": []any{map[string]any{"count": 1, "response": map[string]any{"status": 200, "body": "mock through MCP"}}}, "exhaustion": "repeatLast"}}}}, &revision)
	tool("vilox_network_apply", map[string]any{"revision": revision["revision"], "sessionIds": []string{session.SessionID}, "expectedGenerations": map[string]string{session.SessionID: session.Generation}}, nil)
	get("mock through MCP")
	var beforeReset []contracts.NetworkSession
	tool("vilox_network_status", map[string]any{}, &beforeReset)
	pin := beforeReset[0].MockStates[0]
	var state contracts.NetworkMockStateView
	tool("vilox_network_state_reset", map[string]any{"stateRef": pin.StateRef, "expectedGeneration": "1"}, &state)
	if state.State.HeadGeneration != "2" {
		t.Fatal(state)
	}
	tool("vilox_network_state_get", map[string]any{"stateRef": pin.StateRef, "generation": pin.Generation}, &state)
	if state.Generation.Generation != "1" || state.Generation.Allocated != "1" {
		t.Fatal("reset overwrote original allocation", state)
	}
	tool("vilox_network_close", map[string]any{"sessionId": session.SessionID}, nil)
	var sessions []contracts.NetworkSession
	tool("vilox_network_status", map[string]any{}, &sessions)
	if len(sessions) != 1 || sessions[0].SessionID != session.SessionID || sessions[0].State != "ended" {
		t.Fatal(sessions)
	}
	if response, err := httpClient.Get(origin.URL + "/after-close"); err == nil {
		response.Body.Close()
		t.Fatal("closed proxy still accepted requests")
	}
}
