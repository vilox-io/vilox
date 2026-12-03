package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/mcpserver"
	"dev.vilox/engine/internal/runtimecontrol"
)

// A downloaded plugin can bootstrap the shared installation without a Mac App
// or global CLI. Its bundled runtime is only a first-install seed; a client
// never replaces an installation selected by the explicit installer. Bootstrap
// is deferred until Engine use; protocol discovery does not touch the registry.
func mcpCommand(input io.Reader, output io.Writer, root, socket, workspace string, args []string) int {
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	runtime := flags.String("runtime", "", "bundled payload to seed an absent installation on first Engine use")
	if flags.Parse(args) != nil || flags.NArg() != 0 {
		return 64
	}
	bootstrapped := false
	var installMu sync.Mutex
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveMCPContext(ctx, input, output, func(ctx context.Context) (*client.Client, error) {
		installMu.Lock()
		defer installMu.Unlock()
		if *runtime != "" && !bootstrapped {
			paths, err := runtimecontrol.DefaultPaths()
			if err != nil {
				return nil, err
			}
			// Existing active payloads are verified and reused, even when this
			// long-lived adapter was launched from an older bundled payload.
			// Actual launch keeps its own readiness budget after first install.
			if _, err = paths.EnsureInstalled(ctx, *runtime); err != nil {
				return nil, err
			}
			bootstrapped = true
		}
		c, err := connectEngineContext(ctx, root, socket, true)
		if errs.HasCode(err, "RUNTIME_VERSION_CONFLICT") {
			return nil, fmt.Errorf("%w: reconnect Vilox MCP using the matching installed plugin before selecting a workspace or dispatching tools", err)
		}
		return c, err
	}, workspace)
}

func mcpRPCError(err error) map[string]any {
	result := map[string]any{"code": -32000, "message": err.Error()}
	if details := structuredCallError(err); details != nil {
		result["data"] = details
	}
	return result
}

// A connection begins with bootstrap reads. Explicit selection binds it to one
// project; a bound connection cannot switch.
type mcpConnection struct {
	bootstrap      func(context.Context) (*client.Client, error)
	client         *client.Client
	workspace      string
	requested      string
	selectionError error
	scopes         []string
	policy         map[string]any
	deviceClient   *client.Client
	deviceError    error
}

func closeMCPClient(_ context.Context, c *client.Client) error {
	defer c.HTTP.CloseIdleConnections()
	return nil
}
func (s *mcpConnection) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var cleanupErrors []error
	for _, c := range []*client.Client{s.client, s.deviceClient} {
		if c != nil {
			cleanupErrors = append(cleanupErrors, closeMCPClient(ctx, c))
		}
	}
	return errors.Join(cleanupErrors...)
}

func (s *mcpConnection) selectWorkspace(ctx context.Context, workspace string) (err error) {
	if workspace == "" {
		return errors.New("WORKSPACE_REQUIRED: select an exact workspaceId using vilox_workspace action=list")
	}
	if s.workspace != "" {
		if workspace != s.workspace {
			return errors.New("WORKSPACE_SCOPE_LOCKED: open a new MCP connection for another project")
		}
		return nil
	}
	if s.requested != "" && workspace != s.requested {
		return errors.New("WORKSPACE_SCOPE_LOCKED: explicit --workspace scope cannot be replaced")
	}
	if s.selectionError != nil {
		return s.selectionError
	}
	// Selection may bind the connection even when its response is lost. Preserve
	// that attempt's original error; only a new connection may retry.
	defer func() {
		if err != nil {
			s.selectionError = err
		}
	}()
	if s.deviceClient != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		old := s.deviceClient
		s.deviceClient = nil
		closeErr := closeMCPClient(cleanup, old)
		cancel()
		if closeErr != nil {
			return closeErr
		}
	}
	root, err := s.bootstrap(ctx)
	if err != nil {
		return err
	}
	defer root.HTTP.CloseIdleConnections()
	body, err := root.Call(ctx, "studio.status", "", map[string]any{})
	if err != nil {
		return err
	}
	var status struct {
		Protocol string `json:"protocolVersion"`
		Schema   string `json:"schemaHash"`
	}
	if json.Unmarshal(body, &status) != nil || status.Protocol != contracts.ProtocolVersion || status.Schema != contracts.SchemaHash {
		return errors.New("STUDIO_SCHEMA_MISMATCH: reconnect Vilox MCP using matching installed Engine and plugin artifacts")
	}
	delegated := root.As("mcp")
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err = errors.Join(err, closeMCPClient(cleanup, delegated))
		}
	}()
	body, err = delegated.Call(ctx, "policy.get", workspace, map[string]any{})
	if err != nil {
		return err
	}
	var policy struct {
		Policy map[string]any `json:"policy"`
	}
	if json.Unmarshal(body, &policy) != nil {
		return errors.New("MCP_POLICY_INVALID")
	}
	s.client, s.workspace = delegated, workspace
	s.policy, _ = policy.Policy["mcp"].(map[string]any)
	s.scopes = authz.MCPScopes(s.policy)
	return nil
}

func (s *mcpConnection) deviceConnection(ctx context.Context) (*client.Client, error) {
	if s.deviceClient != nil {
		return s.deviceClient, nil
	}
	if s.deviceError != nil {
		return nil, s.deviceError
	}
	root, err := s.bootstrap(ctx)
	if err != nil {
		s.deviceError = err
		return nil, err
	}
	defer root.HTTP.CloseIdleConnections()
	body, err := root.Call(ctx, "studio.status", "", map[string]any{})
	var status struct {
		Protocol string `json:"protocolVersion"`
		Schema   string `json:"schemaHash"`
	}
	if err == nil && (json.Unmarshal(body, &status) != nil || status.Protocol != contracts.ProtocolVersion || status.Schema != contracts.SchemaHash) {
		err = errors.New("STUDIO_SCHEMA_MISMATCH: reconnect Vilox MCP using matching installed Engine and plugin artifacts")
	}
	if err != nil {
		s.deviceError = err
		return nil, err
	}
	s.deviceClient = root.As("mcp")
	return s.deviceClient, nil
}
func (s *mcpConnection) ready(ctx context.Context) error {
	if s.selectionError != nil {
		return s.selectionError
	}
	if s.workspace == "" && s.requested != "" {
		return s.selectWorkspace(ctx, s.requested)
	}
	if s.workspace == "" {
		return errors.New("MCP_WORKSPACE_REQUIRED: use vilox_workspace action=list then action=select with the intended project")
	}
	return nil
}
func (s *mcpConnection) permits(name string, info contracts.MethodInfo) bool {
	if info.MCP == "" {
		return false
	}
	if name == "studio.status" || name == "workspace.list" {
		return true
	}
	if s.workspace == "" {
		return s.requested == "" && contracts.DeviceManagementMethod(name) && authz.MCPAllowed(info, []string{"view", "device.manage"}, map[string]any{"device": true})
	}
	return authz.MCPAllowed(info, s.scopes, s.policy)
}
func mcpResult(value any, err error) map[string]any {
	if err != nil {
		result := map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}}
		if details := structuredCallError(err); details != nil {
			result["structuredContent"] = details
		}
		return result
	}
	var text string
	if raw, ok := value.(json.RawMessage); ok {
		text = string(raw)
	} else {
		raw, _ := json.Marshal(value)
		text = string(raw)
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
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

// Drain an oversized line in bounded fragments so the next valid request can
// still be parsed. A newline is transport framing, not part of the JSON budget.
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

func serveMCPContext(parent context.Context, input io.Reader, output io.Writer, bootstrap func(context.Context) (*client.Client, error), workspace string) int {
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
	s := &mcpConnection{bootstrap: bootstrap, requested: workspace}
	encoder := json.NewEncoder(output)
	var outputMu, pendingMu sync.Mutex
	pending := map[string]context.CancelFunc{}
	code := 0
	write := func(response map[string]any, changed bool) {
		outputMu.Lock()
		defer outputMu.Unlock()
		if code != 0 {
			return
		}
		if encoder.Encode(response) != nil {
			code = 74
			cancel()
			return
		}
		if changed {
			for _, method := range []string{"notifications/tools/list_changed", "notifications/resources/list_changed"} {
				if encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": method}) != nil {
					code = 74
					cancel()
					return
				}
			}
		}
	}
	errorReply := func(id json.RawMessage, number int, message string) {
		write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": number, "message": message}}, false)
	}
	var requests sync.WaitGroup
	prepared := make(chan struct{})
	close(prepared)
	reader := bufio.NewReaderSize(input, 64<<10)
	for {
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
					prior, next := prepared, make(chan struct{})
					independent := req.Method == "ping" || req.Method == "initialize"
					if !independent {
						prepared = next
					}
					requests.Add(1)
					go func() {
						defer requests.Done()
						defer stop()
						var removeOnce sync.Once
						unregister := func() { removeOnce.Do(func() { pendingMu.Lock(); delete(pending, key); pendingMu.Unlock() }) }
						defer unregister()
						var result, rpcErr any
						changed := false
						if independent {
							// These protocol methods never inspect or change connection scope.
							isolated := &mcpConnection{}
							result, rpcErr, _ = isolated.handle(requestContext, req, func() {})
						} else {
							select {
							case <-prior:
								result, rpcErr, changed = s.handle(requestContext, req, func() { close(next) })
							case <-requestContext.Done():
								rpcErr = mcpRPCError(requestContext.Err())
								// Return cancellation promptly without allowing later preparation to
								// pass the earlier scope change. Shutdown still joins this barrier.
								defer func() { <-prior; close(next) }()
							}
						}
						if requestContext.Err() != nil && rpcErr != nil {
							cancelled := map[string]any{"code": -32800, "message": "Request cancelled"}
							// Transport cancellation can leave a mutation's effect unknown. Keep
							// its exact Engine request locator even in the protocol error reply.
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
						// A client may reuse an ID as soon as it reads the response.
						unregister()
						write(response, changed)
					}()
				}
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	// Closing stdin ends the MCP session, including caller-owned RPCs.
	cancel()
	requests.Wait()
	if err := s.close(); err != nil {
		writeCLIError(os.Stderr, err)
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
	if code != 0 {
		return code
	}
	return 0
}

// Connection preparation follows wire order, while engine RPCs run independently.
// Only this phase accesses mutable connection scope state; finish releases the
// next request before a potentially long tool call enters its owner.
func (s *mcpConnection) handle(ctx context.Context, req mcpRequest, release func()) (result any, rpcErr any, becameBound bool) {
	wasUnbound := s.workspace == ""
	var once sync.Once
	finish := func() { once.Do(func() { becameBound = wasUnbound && s.workspace != ""; release() }) }
	defer finish()
	if err := ctx.Err(); err != nil {
		return nil, mcpRPCError(err), false
	}
	switch req.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{"listChanged": true}, "resources": map[string]any{"listChanged": true}}, "serverInfo": map[string]any{"name": "vilox-rune", "version": buildVersion}, "instructions": "Device and App management can be used without a test workspace. For project work, use vilox_workspace action=list then action=select with the user's intended project. Explicit project selection is fixed and its device/run permissions are enforced. Discovery does not start the Engine."}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		// An unselected connection exposes bootstrap tools without I/O.
		// A failed selection must remain visible instead of selecting again.
		if s.selectionError != nil {
			rpcErr = mcpRPCError(s.selectionError)
			break
		}
		result = map[string]any{"tools": mcpserver.Tools(s.permits)}
	case "tools/call":
		name, _ := req.Params["name"].(string)
		args, ok := req.Params["arguments"].(map[string]any)
		if !ok {
			args = map[string]any{}
		}
		value, err, toolRPCError, failed := s.callTool(ctx, name, args, finish)
		if toolRPCError != nil {
			rpcErr = toolRPCError
			break
		}
		if err != nil && ctx.Err() != nil {
			rpcErr = mcpRPCError(err)
			break
		}
		result = mcpResult(value, err)
		if failed {
			result.(map[string]any)["isError"] = true
		}
	case "resources/list":
		resources := []any{}
		if s.workspace != "" {
			resources = append(resources, map[string]any{"uri": "vilox://runs", "name": "Vilox runs", "mimeType": "application/json"})
		}
		result = map[string]any{"resources": resources}
	case "resources/read":
		uri, _ := req.Params["uri"].(string)
		if uri != "vilox://runs" {
			rpcErr = map[string]any{"code": -32602, "message": "Unknown resource"}
			break
		}
		if err := s.ready(ctx); err != nil {
			rpcErr = mcpRPCError(err)
			break
		}
		c, workspace := s.client, s.workspace
		finish()
		body, err := c.Call(ctx, "run.list", workspace, map[string]any{})
		if err != nil {
			rpcErr = mcpRPCError(err)
		} else {
			result = map[string]any{"contents": []any{map[string]any{"uri": uri, "mimeType": "application/json", "text": string(body)}}}
		}
	default:
		rpcErr = map[string]any{"code": -32601, "message": "Method not found"}
	}
	return
}

// callTool is the single MCP/CLI tool execution path. It performs the canonical
// workspace, policy, argument and connection checks before invoking the Engine.
// Callers only wrap the same value/error into their transport's result envelope.
func (s *mcpConnection) callTool(ctx context.Context, name string, args map[string]any, finish func()) (value any, err error, rpcErr map[string]any, failed bool) {
	action, _ := args["action"].(string)
	if name == "vilox_workspace" && action == "select" {
		ws, _ := args["workspaceId"].(string)
		selectionParams, hasParams := args["params"]
		emptyParams, paramsObject := selectionParams.(map[string]any)
		if ws == "" || len(args) != 2 && !(len(args) == 3 && hasParams && paramsObject && len(emptyParams) == 0) {
			return nil, nil, map[string]any{"code": -32602, "message": "workspace select requires action and an explicit workspaceId"}, false
		}
		err := s.selectWorkspace(ctx, ws)
		return map[string]any{"workspaceId": s.workspace, "scopeLocked": err == nil, "runAllowed": s.permits("run.start", contracts.Methods["run.start"]), "freezeAllowed": s.permits("case.freeze", contracts.Methods["case.freeze"]), "deviceAllowed": s.permits("manual.open", contracts.Methods["manual.open"]), "networkAllowed": s.permits("network.open", contracts.Methods["network.open"])}, err, nil, false
	}
	method := mcpserver.Resolve(name, action)
	info, exists := contracts.Methods[method]
	if !exists || info.MCP != name {
		return nil, nil, map[string]any{"code": -32602, "message": "Unknown tool"}, false
	}
	if method != "studio.status" && method != "workspace.list" && !(contracts.DeviceManagementMethod(method) && s.requested == "" && s.workspace == "") {
		if err := s.ready(ctx); err != nil {
			return nil, err, nil, false
		}
	}
	if !s.permits(method, info) {
		return nil, nil, map[string]any{"code": -32602, "message": "Tool not permitted by this connection's project policy"}, false
	}
	ws, _ := args["workspaceId"].(string)
	if ws != "" && ws != s.workspace {
		return nil, nil, map[string]any{"code": -32602, "message": "Workspace outside selected scope"}, false
	}
	for key := range args {
		if key != "params" && key != "workspaceId" && key != "action" {
			return nil, nil, map[string]any{"code": -32602, "message": "Invalid tool arguments"}, false
		}
	}
	params, ok := args["params"].(map[string]any)
	if !ok {
		return nil, nil, map[string]any{"code": -32602, "message": "params must be an object"}, false
	}
	c := s.client
	if c == nil && contracts.DeviceManagementMethod(method) {
		c, err = s.deviceConnection(ctx)
		if err != nil {
			return nil, err, nil, false
		}
	}
	if c == nil {
		c, err = s.bootstrap(ctx)
		if err != nil {
			return nil, err, nil, false
		}
		defer c.HTTP.CloseIdleConnections()
	}
	workspace := s.workspace
	if finish != nil {
		finish()
	}
	body, err := c.Call(ctx, method, workspace, params)
	if err == nil && method == "manual.observe" {
		body, err = mcpserver.Screen(body)
	}
	if err != nil {
		return nil, err, nil, false
	}
	failed = mcpserver.NativeFailed(method, body)
	if returnsAppOperation(method) {
		var op contracts.AppOperation
		if json.Unmarshal(body, &op) == nil && !appOperationSucceeded(op) {
			failed = true
		}
	}
	return body, nil, nil, failed
}
