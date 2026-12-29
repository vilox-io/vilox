package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/mcpserver"
	"github.com/vilox-io/vilox/engine/internal/runtimecontrol"
)

func mcpCommand(input io.Reader, output io.Writer, launch runtimecontrol.Launch, args []string) int {
	if len(args) != 0 {
		return usageError("vilox mcp (stdio MCP server, no arguments)")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveMCPContext(ctx, input, output, func(ctx context.Context) (*client.Client, error) {
		engine, err := connectEngineContext(ctx, launch, true)
		if err != nil {
			return nil, err
		}
		return client.New(engine.RestrictedSocket, "mcp"), nil
	})
}

func mcpRPCError(err error) map[string]any {
	result := map[string]any{"code": -32000, "message": err.Error()}
	if details := structuredCallError(err); details != nil {
		result["data"] = details
	} else if code := errs.CodeOf(err); code != "" {
		result["data"] = map[string]any{"error": map[string]any{"code": code, "message": err.Error()}}
	}
	return result
}

type mcpConnection struct {
	bootstrap func(context.Context) (*client.Client, error)
	mu        sync.Mutex
	client    *client.Client
}

func (s *mcpConnection) close() error {
	if s.client != nil {
		defer s.client.HTTP.CloseIdleConnections()
	}
	return nil
}

func (s *mcpConnection) ensure(ctx context.Context) (*client.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		return s.client, nil
	}
	c, err := s.bootstrap(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkEngine(ctx, c, "MCP"); err != nil {
		return nil, err
	}
	s.client = c
	return c, nil
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  map[string]any  `json:"params"`
}

func mcpID(raw json.RawMessage) string {
	var id any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&id) != nil {
		return ""
	}
	switch value := id.(type) {
	case string:
		return "string:" + value
	case json.Number:
		return "number:" + value.String()
	default:
		return ""
	}
}

const mcpMaxLineBytes = 2 << 20

func readMCPLine(reader *bufio.Reader) (line []byte, oversized bool, err error) {
	for {
		fragment, readErr := reader.ReadSlice('\n')
		if len(fragment) > 0 && fragment[len(fragment)-1] == '\n' {
			fragment = fragment[:len(fragment)-1]
		}
		if !oversized {
			if len(line)+len(fragment) > mcpMaxLineBytes {
				oversized = true
				line = nil
			} else {
				line = append(line, fragment...)
			}
		}
		if readErr == bufio.ErrBufferFull {
			continue
		}
		return line, oversized, readErr
	}
}

func serveMCPContext(parent context.Context, input io.Reader, output io.Writer, bootstrap func(context.Context) (*client.Client, error)) int {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	readStopped := make(chan struct{})
	stopRead := context.AfterFunc(ctx, func() {
		defer close(readStopped)
		if closer, ok := input.(io.Closer); ok {
			_ = closer.Close()
		}
	})
	defer func() {
		if !stopRead() {
			<-readStopped
		}
	}()
	s := &mcpConnection{bootstrap: bootstrap}
	encoder := json.NewEncoder(output)
	var outputMu, pendingMu sync.Mutex
	pending := map[string]context.CancelFunc{}
	code := 0
	write := func(response map[string]any) {
		outputMu.Lock()
		defer outputMu.Unlock()
		if code != 0 {
			return
		}
		if encoder.Encode(response) != nil {
			code = 74
			cancel()
		}
	}
	errorReply := func(id json.RawMessage, number int, message string) {
		write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": number, "message": message}})
	}
	var requests sync.WaitGroup
	reader := bufio.NewReaderSize(input, 64<<10)
	for {
		// Wait before consuming stdin. An idle MCP can then exec the selected
		// CLI with the entire next request still in the pipe.
		if input == os.Stdin && reader.Buffered() == 0 {
			ready, err := unix.Poll([]unix.PollFd{{Fd: 0, Events: unix.POLLIN}}, 1000)
			if ctx.Err() != nil {
				break
			}
			if err == unix.EINTR || ready == 0 && err == nil {
				continue
			}
			pendingMu.Lock()
			idle := len(pending) == 0
			pendingMu.Unlock()
			if idle && err == nil {
				requests.Wait()
				if err := followMCPUpdate(); err != nil {
					writeCLIError(os.Stderr, err)
					code = cliErrorExit(err)
					break
				}
			}
		}
		line, oversized, readErr := readMCPLine(reader)
		if readErr != nil && readErr != io.EOF {
			if ctx.Err() == nil {
				outputMu.Lock()
				code = 74
				outputMu.Unlock()
			}
			cancel()
			break
		}
		if len(line) == 0 && !oversized && readErr == io.EOF {
			break
		}
		if oversized {
			errorReply(json.RawMessage("null"), -32700, "Parse error: request exceeds 2 MB")
		} else {
			var req mcpRequest
			decoder := json.NewDecoder(bytes.NewReader(line))
			decoder.UseNumber()
			if !json.Valid(line) {
				errorReply(json.RawMessage("null"), -32700, "Parse error")
			} else if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF || req.JSONRPC != "2.0" || req.Method == "" {
				errorReply(json.RawMessage("null"), -32600, "Invalid Request")
			} else if len(req.ID) == 0 {
				if req.Method == "notifications/cancelled" {
					raw, _ := json.Marshal(req.Params["requestId"])
					pendingMu.Lock()
					if stop := pending[mcpID(raw)]; stop != nil {
						stop()
					}
					pendingMu.Unlock()
				}
			} else if key := mcpID(req.ID); key == "" {
				errorReply(json.RawMessage("null"), -32600, "Invalid Request ID")
			} else {
				requestContext, stop := context.WithCancel(ctx)
				pendingMu.Lock()
				_, duplicate := pending[key]
				if !duplicate {
					pending[key] = stop
				}
				pendingMu.Unlock()
				if duplicate {
					stop()
					errorReply(req.ID, -32600, "Request ID is already in flight")
				} else {
					requests.Add(1)
					go func() {
						defer requests.Done()
						defer stop()
						result, rpcErr := s.handle(requestContext, req)
						pendingMu.Lock()
						delete(pending, key)
						pendingMu.Unlock()
						if requestContext.Err() != nil && rpcErr != nil {
							cancelled := map[string]any{"code": -32800, "message": "Request cancelled"}
							if original, ok := rpcErr.(map[string]any); ok && original["data"] != nil {
								cancelled["data"] = original["data"]
							}
							rpcErr, result = cancelled, nil
						}
						response := map[string]any{"jsonrpc": "2.0", "id": req.ID}
						if rpcErr != nil {
							response["error"] = rpcErr
						} else {
							response["result"] = result
						}
						write(response)
					}()
				}
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	cancel()
	requests.Wait()
	if err := s.close(); err != nil {
		outputMu.Lock()
		if code == 0 {
			code = 69
		}
		outputMu.Unlock()
	}
	outputMu.Lock()
	defer outputMu.Unlock()
	if parent.Err() != nil {
		return cliErrorExit(parent.Err())
	}
	return code
}

func (s *mcpConnection) handle(ctx context.Context, req mcpRequest) (any, any) {
	if err := ctx.Err(); err != nil {
		return nil, mcpRPCError(err)
	}
	switch req.Method {
	case "initialize":
		instructions := "Applications, devices, runs, cases and conversations can be browsed globally. Plugins, catalog sources, resources and model configuration are workspace-scoped. Pass application (logical appId, name, or package ID) or workspaceId at the top level alongside action and params for workspace-scoped tools. Selectors apply only to that call. The Engine resolves run, session and other object IDs."
		if skillDir() != "" {
			instructions += " Read vilox://skill for setup and vilox://skill/testing for authoring, debugging and verification."
		}
		return map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"listChanged": false},
			},
			"serverInfo":   map[string]any{"name": "vilox", "version": buildVersion},
			"instructions": instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": mcpserver.Tools()}, nil
	case "tools/call":
		name, _ := req.Params["name"].(string)
		args, ok := req.Params["arguments"].(map[string]any)
		if !ok {
			args = map[string]any{}
		}
		value, err, rpcErr, failed := s.callTool(ctx, name, args)
		if rpcErr != nil {
			return nil, rpcErr
		}
		if err != nil && ctx.Err() != nil {
			return nil, mcpRPCError(err)
		}
		result := mcpResult(value, err)
		if failed {
			result["isError"] = true
		}
		return result, nil
	case "resources/list":
		resources := []any{map[string]any{"uri": "vilox://runs", "name": "Vilox runs", "mimeType": "application/json"}}
		resources = append(resources, skillResourceList()...)
		return map[string]any{"resources": resources}, nil
	case "resources/read":
		uri, _ := req.Params["uri"].(string)
		if uri != "vilox://runs" {
			path := skillResourceFile(uri)
			if path == "" {
				return nil, map[string]any{"code": -32602, "message": "Unknown resource"}
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, map[string]any{"code": -32603, "message": "Unable to read bundled skill"}
			}
			return map[string]any{"contents": []any{map[string]any{"uri": uri, "mimeType": "text/markdown", "text": string(data)}}}, nil
		}
		c, err := s.ensure(ctx)
		if err != nil {
			return nil, mcpRPCError(err)
		}
		body, err := c.Call(ctx, "run.list", "", map[string]any{})
		if err != nil {
			return nil, mcpRPCError(err)
		}
		return map[string]any{"contents": []any{map[string]any{"uri": uri, "mimeType": "application/json", "text": string(body)}}}, nil
	default:
		return nil, map[string]any{"code": -32601, "message": "Method not found"}
	}
}

func (s *mcpConnection) callTool(ctx context.Context, name string, args map[string]any) (value any, err error, rpcErr map[string]any, failed bool) {
	action, _ := args["action"].(string)
	method := mcpserver.Resolve(name, action)
	if method == "" {
		return nil, nil, map[string]any{"code": -32602, "message": "Unknown tool action"}, false
	}
	for key := range args {
		if key != "params" && key != "workspaceId" && key != "application" && key != "action" {
			return nil, nil, map[string]any{"code": -32602, "message": "Invalid tool arguments"}, false
		}
	}
	workspace := ""
	application := ""
	if raw, ok := args["workspaceId"]; ok {
		requested, valid := raw.(string)
		if !valid {
			return nil, nil, map[string]any{"code": -32602, "message": "workspaceId must be a string"}, false
		}
		if strings.TrimSpace(requested) == "" {
			return nil, nil, map[string]any{"code": -32602, "message": "workspaceId must not be empty"}, false
		}
		workspace = strings.TrimSpace(requested)
	}
	if raw, ok := args["application"]; ok {
		requested, valid := raw.(string)
		if !valid {
			return nil, nil, map[string]any{"code": -32602, "message": "application must be a string"}, false
		}
		if strings.TrimSpace(requested) == "" {
			return nil, nil, map[string]any{"code": -32602, "message": "application must not be empty"}, false
		}
		application = requested
	}
	params, ok := args["params"].(map[string]any)
	if !ok {
		if _, present := args["params"]; present {
			return nil, nil, map[string]any{"code": -32602, "message": "params must be an object"}, false
		}
		params = map[string]any{}
	}
	// A selector inside params could otherwise be ignored and route a call
	// to the sole accessible workspace. Some methods also have a workspaceId
	// parameter of their own (for example workspace.update).
	for _, key := range []string{"workspaceId", "application"} {
		if _, supplied := params[key]; !supplied {
			continue
		}
		fields, _ := commandParameterSchema(method)["properties"].(map[string]any)
		if _, declared := fields[key]; !declared {
			return nil, nil, map[string]any{
				"code": -32602, "message": "Pass " + key + " beside action and params for " + method,
			}, false
		}
	}
	c, err := s.ensure(ctx)
	if err != nil {
		return nil, err, nil, false
	}
	workspace, selectedApplication, err := resolveCommandSelection(ctx, c, workspace, application, method, params)
	if err != nil {
		return nil, err, nil, false
	}
	params, err = applyApplicationParam(method, params, selectedApplication)
	if err != nil {
		return nil, err, nil, false
	}
	body, err := c.Call(ctx, method, workspace, params)
	if err != nil {
		return nil, err, nil, false
	}
	return body, nil, nil, client.NativeFailed(method, body)
}

func mcpResult(value any, err error) map[string]any {
	if err != nil {
		result := map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}}
		if details := structuredCallError(err); details != nil {
			result["structuredContent"] = details
		} else if code := errs.CodeOf(err); code != "" {
			result["structuredContent"] = map[string]any{"error": map[string]any{"code": code, "message": err.Error()}}
		}
		return result
	}
	var raw json.RawMessage
	raw, ok := value.(json.RawMessage)
	if !ok {
		raw, _ = json.Marshal(value)
	}
	result := map[string]any{"content": []any{map[string]any{"type": "text", "text": string(raw)}}}
	if json.Valid(raw) {
		result["structuredContent"] = raw
	}
	return result
}
