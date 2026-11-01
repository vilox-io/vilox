package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/mcpserver"
)

func mcpProtocolHost(t *testing.T, handler http.HandlerFunc) *client.Client {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "vilox-protocol-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "rpc")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	c := client.New(socket, "")
	t.Cleanup(func() { c.HTTP.CloseIdleConnections(); _ = server.Close(); <-done })
	return c
}

type protocolMessage struct {
	ID     any            `json:"id"`
	Method string         `json:"method"`
	Result map[string]any `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func TestMCPStdioConcurrentCancellationWithTypedIDs(t *testing.T) {
	started, cancelled := make(chan string, 2), make(chan string, 2)
	root := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
		var req contracts.APIRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		probe, _ := req.Params["probe"].(string)
		started <- probe
		<-r.Context().Done()
		cancelled <- probe
	})
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	defer writer.Close()
	defer reader.Close()
	done := make(chan int, 1)
	go func() {
		done <- serveMCPContext(ctx, input, output, func(context.Context) (*client.Client, error) { return root, nil }, "")
		output.Close()
	}()
	write := func(raw string) {
		t.Helper()
		if _, err := io.WriteString(writer, raw+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	decoder := json.NewDecoder(reader)
	read := func() protocolMessage {
		t.Helper()
		var reply protocolMessage
		if err := decoder.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	tool := func(id any, probe string) string {
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": semanticTool("workspace.list", map[string]any{"params": map[string]any{"probe": probe}})})
		return string(raw)
	}
	write(tool(7, "number"))
	write(tool("7", "string"))
	for range 2 {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent engine calls did not start")
		}
	}
	write(strings.TrimSpace(mcpMessage(8, "ping", nil)))
	if reply := read(); reply.ID != float64(8) || reply.Error != nil {
		t.Fatal("long RPC blocked ping", reply)
	}
	write(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"7"}}`)
	if reply := read(); reply.ID != "7" || reply.Error == nil || reply.Error.Code != -32800 {
		t.Fatal("string ID was not cancelled", reply)
	}
	select {
	case got := <-cancelled:
		if got != "string" {
			t.Fatal("cancellation crossed ID types", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RPC request context was not cancelled")
	}
	select {
	case got := <-cancelled:
		t.Fatal("independent numeric request cancelled", got)
	default:
	}
	write(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	if reply := read(); reply.ID != float64(7) || reply.Error == nil || reply.Error.Code != -32800 {
		t.Fatal(reply)
	}
	select {
	case got := <-cancelled:
		if got != "number" {
			t.Fatal(got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("numeric request context was not cancelled")
	}
	write(strings.TrimSpace(mcpMessage(9, "ping", nil)))
	if reply := read(); reply.ID != float64(9) || reply.Error != nil {
		t.Fatal("cancel poisoned connection", reply)
	}
	writer.Close()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatal(code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("MCP did not drain completed requests on EOF")
	}
}

func TestMCPOversizedLineReturnsParseErrorAndContinues(t *testing.T) {
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer writer.Close()
	defer reader.Close()
	done := make(chan int, 1)
	go func() {
		done <- serveMCPContext(ctx, input, output, func(context.Context) (*client.Client, error) {
			t.Error("parse error connected engine")
			return nil, nil
		}, "")
		output.Close()
	}()
	_, err := io.WriteString(writer, strings.Repeat("x", mcpMaxLineBytes+1)+"\n")
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(reader)
	var failure protocolMessage
	if err := decoder.Decode(&failure); err != nil || failure.Error == nil || failure.Error.Code != -32700 || failure.ID != nil {
		t.Fatal(failure, err)
	}
	_, err = io.WriteString(writer, mcpMessage(4, "ping", nil))
	if err != nil {
		t.Fatal(err)
	}
	var ping protocolMessage
	if err := decoder.Decode(&ping); err != nil || ping.ID != float64(4) || ping.Error != nil {
		t.Fatal("valid line after oversized input was lost", ping, err)
	}
	writer.Close()
	if code := <-done; code != 0 {
		t.Fatal(code)
	}
	// A final oversized line does not require its framing newline to report it.
	var final bytes.Buffer
	if code := serveMCP(strings.NewReader(strings.Repeat("x", mcpMaxLineBytes+1)), &final, func() (*client.Client, error) { t.Fatal("parse error connected"); return nil, nil }, ""); code != 0 {
		t.Fatal(code, final.String())
	}
	if err := json.Unmarshal(bytes.TrimSpace(final.Bytes()), &failure); err != nil || failure.Error == nil || failure.Error.Code != -32700 {
		t.Fatal(final.String(), err)
	}
}

func TestMCPShutdownCancelsInflightRPCAndJoinsRequests(t *testing.T) {
	for _, end := range []string{"cancel", "eof"} {
		t.Run(end, func(t *testing.T) { testMCPShutdown(t, end) })
	}
}

func testMCPShutdown(t *testing.T, end string) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	root := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(cancelled)
	})
	input, writer := io.Pipe()
	defer writer.Close()
	var output bytes.Buffer
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan int, 1)
	go func() {
		done <- serveMCPContext(ctx, input, &output, func(context.Context) (*client.Client, error) { return root, nil }, "")
	}()
	if _, err := io.WriteString(writer, mcpTool(1, "workspace.list", map[string]any{"params": map[string]any{}})); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("RPC did not start")
	}
	if end == "eof" {
		_ = writer.Close()
	} else {
		stop()
	}
	want := 130
	if end == "eof" {
		want = 0
	}
	select {
	case code := <-done:
		if code != want {
			t.Fatal(code, output.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown left a request or reader running")
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not cancel HTTP request")
	}
}

func TestMCPAnnotationsComeFromMethodMetadata(t *testing.T) {
	root, _ := testMCPHost(t)
	replies, _, _ := mcpReplies(t, mcpMessage(1, "tools/list", nil)+mcpTool(2, "workspace.select", map[string]any{"workspaceId": "one"})+mcpMessage(3, "tools/list", nil), "", func() (*client.Client, error) { return root, nil })
	for _, id := range []int{1, 3} {
		for _, raw := range replies[id]["result"].(map[string]any)["tools"].([]any) {
			tool := raw.(map[string]any)
			name := tool["name"].(string)
			actions := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)["action"].(map[string]any)["enum"].([]any)
			destructive, readOnly := false, true
			for _, a := range actions {
				if name == "vilox_workspace" && a == "select" {
					readOnly = false
					continue
				}
				method := mcpserver.Resolve(name, a.(string))
				if method == "" {
					t.Fatal(name, a)
				}
				info := contracts.Methods[method]
				destructive = destructive || info.Destructive
				readOnly = readOnly && !info.Mutates
			}
			annotations := tool["annotations"].(map[string]any)
			if annotations["destructiveHint"] != destructive || annotations["readOnlyHint"] != readOnly {
				t.Fatal(tool)
			}
		}
	}
}

func TestMCPCancellationReachesWorkspaceSelection(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	var once sync.Once
	root := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
		var req contracts.APIRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "studio.status" {
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"protocolVersion": contracts.ProtocolVersion, "schemaHash": contracts.SchemaHash}})
			return
		}
		if req.Method != "auth.delegateMcp" {
			t.Error(req.Method)
			return
		}
		once.Do(func() { close(started) })
		<-r.Context().Done()
		close(cancelled)
	})
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	defer writer.Close()
	defer reader.Close()
	done := make(chan int, 1)
	go func() {
		done <- serveMCPContext(ctx, input, output, func(context.Context) (*client.Client, error) { return root, nil }, "")
		output.Close()
	}()
	_, _ = io.WriteString(writer, mcpTool(2, "workspace.select", map[string]any{"workspaceId": "one"}))
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("selection did not start")
	}
	_, _ = io.WriteString(writer, mcpMessage(3, "tools/list", nil))
	_, _ = io.WriteString(writer, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}`+"\n")
	decoder := json.NewDecoder(reader)
	var waiting protocolMessage
	if err := decoder.Decode(&waiting); err != nil || waiting.ID != float64(3) || waiting.Error == nil || waiting.Error.Code != -32800 {
		t.Fatal("queued request did not cancel independently", waiting, err)
	}
	_, _ = io.WriteString(writer, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`+"\n")
	var reply protocolMessage
	if err := decoder.Decode(&reply); err != nil || reply.Error == nil || reply.Error.Code != -32800 {
		t.Fatal(reply, err)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("delegation context survived cancellation")
	}
	writer.Close()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatal(code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("selection left request running")
	}
}

func TestMCPCancelledMutationRetainsOriginalEngineRequest(t *testing.T) {
	started := make(chan contracts.APIRequest, 1)
	root := mcpProtocolHost(t, func(w http.ResponseWriter, r *http.Request) {
		var req contracts.APIRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		switch req.Method {
		case "studio.status":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]string{"protocolVersion": contracts.ProtocolVersion, "schemaHash": contracts.SchemaHash}})
		case "auth.delegateDevice":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]string{"token": "device-scope"}})
		case "auth.closeMcp":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"revoked": true, "remainingHoldIds": []string{}, "remainingSessionIds": []string{}, "cleanupErrors": []any{}}})
		case "device.app.launch":
			started <- req
			<-r.Context().Done()
		default:
			t.Error("unexpected or replayed mutation", req.Method)
		}
	})
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer writer.Close()
	defer reader.Close()
	done := make(chan int, 1)
	go func() {
		done <- serveMCPContext(ctx, input, output, func(context.Context) (*client.Client, error) { return root, nil }, "")
		output.Close()
	}()
	_, _ = io.WriteString(writer, mcpTool(5, "device.app.launch", map[string]any{"params": map[string]any{"deviceId": "fixture", "appId": "test.app"}}))
	var original contracts.APIRequest
	select {
	case original = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("mutation did not enter delegated RPC")
	}
	_, _ = io.WriteString(writer, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":5}}`+"\n")
	var response struct {
		Error struct {
			Code int              `json:"code"`
			Data client.CallError `json:"data"`
		} `json:"error"`
	}
	if err := json.NewDecoder(reader).Decode(&response); err != nil {
		t.Fatal(err)
	}
	ref := response.Error.Data.Request
	if response.Error.Code != -32800 || original.RequestID == "" || ref.RequestID != original.RequestID || ref.Method != original.Method || !ref.Mutates || ref.Dispatch != client.DispatchUnknown {
		t.Fatal("cancellation lost the original effect locator", response, original)
	}
	writer.Close()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatal(code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("mutation request did not join")
	}
}

func TestMCPCompletedRequestIDCanBeReused(t *testing.T) {
	script := strings.Repeat(mcpMessage(1, "ping", nil), 100)
	code, transcript := mcpTranscript(t, script, func(ctx context.Context, input io.Reader, output io.Writer) int {
		return serveMCPContext(ctx, input, output, func(context.Context) (*client.Client, error) { t.Fatal("ping connected engine"); return nil, nil }, "")
	})
	if code != 0 || strings.Contains(transcript, `"error"`) {
		t.Fatal(code, transcript)
	}
}
