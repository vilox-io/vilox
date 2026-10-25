package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"sort"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/runtimecontrol"
)

// A downloaded plugin can bootstrap the shared installation without a Mac App
// or global CLI. Installation is deferred until an actual Engine tool is used;
// protocol initialization and capability discovery do not touch the registry.
func mcpCommand(input io.Reader, output io.Writer, root, socket, workspace string, args []string) int {
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	runtime := flags.String("runtime", "", "matching bundled payload to install on first Engine use")
	if flags.Parse(args) != nil || flags.NArg() != 0 {
		return 64
	}
	installed := false
	return serveMCP(input, output, func() (*client.Client, error) {
		if *runtime != "" && !installed {
			paths, err := runtimecontrol.DefaultPaths()
			if err != nil {
				return nil, err
			}
			// Installation precedes process startup. connectEngine gives the
			// actual launch its own readiness budget after the payload is ready.
			if _, err = paths.Install(context.Background(), *runtime); err != nil {
				return nil, err
			}
			installed = true
		}
		return connectEngine(root, socket, true)
	}, workspace)
}

func mcpRPCError(err error) map[string]any {
	result := map[string]any{"code": -32000, "message": err.Error()}
	if details := structuredCallError(err); details != nil {
		result["data"] = details
	}
	return result
}

// A connection begins with bootstrap reads. Explicit selection exchanges the
// bootstrap credential for one project token; a bound connection cannot switch.
type mcpConnection struct {
	bootstrap      func() (*client.Client, error)
	client         *client.Client
	workspace      string
	requested      string
	selectionError error
	scopes         []string
	policy         map[string]any
	deviceClient   *client.Client
	deviceError    error
}

func (s *mcpConnection) selectWorkspace(workspace string) (err error) {
	if workspace == "" {
		return errors.New("WORKSPACE_REQUIRED: select an exact workspaceId from vilox_workspace_list")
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
	// Selection may create a delegated principal even when its response is lost.
	// Preserve that attempt's original error; only a new connection may retry.
	defer func() {
		if err != nil {
			s.selectionError = err
		}
	}()
	root, err := s.bootstrap()
	if err != nil {
		return err
	}
	body, err := root.Call(context.Background(), "studio.status", "", map[string]any{})
	if err != nil {
		return err
	}
	var status struct {
		Protocol string `json:"protocolVersion"`
		Schema   string `json:"schemaHash"`
	}
	if json.Unmarshal(body, &status) != nil || status.Protocol != contracts.ProtocolVersion || status.Schema != contracts.SchemaHash {
		return errors.New("STUDIO_SCHEMA_MISMATCH: install matching Vilox Engine and plugin artifacts")
	}
	body, err = root.Call(context.Background(), "auth.delegateMcp", workspace, map[string]any{})
	if err != nil {
		return err
	}
	var credential struct {
		Token     string   `json:"token"`
		Workspace string   `json:"workspaceId"`
		Scopes    []string `json:"scopes"`
	}
	if json.Unmarshal(body, &credential) != nil || credential.Token == "" || credential.Workspace != workspace {
		return errors.New("MCP_DELEGATION_INVALID")
	}
	delegated := root.Delegated(credential.Token)
	body, err = delegated.Call(context.Background(), "policy.get", workspace, map[string]any{})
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
	s.scopes = credential.Scopes
	s.policy, _ = policy.Policy["mcp"].(map[string]any)
	return nil
}

func (s *mcpConnection) deviceConnection() (*client.Client, error) {
	if s.deviceClient != nil {
		return s.deviceClient, nil
	}
	if s.deviceError != nil {
		return nil, s.deviceError
	}
	root, err := s.bootstrap()
	if err != nil {
		s.deviceError = err
		return nil, err
	}
	body, err := root.Call(context.Background(), "studio.status", "", map[string]any{})
	var status struct {
		Protocol string `json:"protocolVersion"`
		Schema   string `json:"schemaHash"`
	}
	if err == nil && (json.Unmarshal(body, &status) != nil || status.Protocol != contracts.ProtocolVersion || status.Schema != contracts.SchemaHash) {
		err = errors.New("STUDIO_SCHEMA_MISMATCH")
	}
	if err == nil {
		body, err = root.Call(context.Background(), "auth.delegateDevice", "", map[string]any{})
	}
	var credential struct {
		Token string `json:"token"`
	}
	if err == nil && (json.Unmarshal(body, &credential) != nil || credential.Token == "") {
		err = errors.New("MCP_DELEGATION_INVALID")
	}
	if err != nil {
		s.deviceError = err
		return nil, err
	}
	s.deviceClient = root.Delegated(credential.Token)
	return s.deviceClient, nil
}
func (s *mcpConnection) ready() error {
	if s.selectionError != nil {
		return s.selectionError
	}
	if s.workspace == "" && s.requested != "" {
		return s.selectWorkspace(s.requested)
	}
	if s.workspace == "" {
		return errors.New("MCP_WORKSPACE_REQUIRED: call vilox_workspace_list then vilox_workspace_select with the intended project")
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
func serveMCP(input io.Reader, output io.Writer, bootstrap func() (*client.Client, error), workspace string) int {
	s := &mcpConnection{bootstrap: bootstrap, requested: workspace}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 65536), 2<<20)
	encoder := json.NewEncoder(output)
	for scanner.Scan() {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  map[string]any  `json:"params"`
		}
		var result any
		var rpcErr any
		wasUnbound := s.workspace == ""
		decoder := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
		decoder.UseNumber()
		if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF {
			rpcErr = map[string]any{"code": -32700, "message": "Parse error"}
			req.ID = json.RawMessage("null")
		} else if len(req.ID) == 0 {
			continue
		} else if req.JSONRPC != "2.0" {
			rpcErr = map[string]any{"code": -32600, "message": "Invalid Request"}
		} else {
			switch req.Method {
			case "initialize":
				result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{"listChanged": true}, "resources": map[string]any{"listChanged": true}}, "serverInfo": map[string]any{"name": "vilox-test", "version": buildVersion}, "instructions": "Device and App management can be used without a test workspace. For project work, use vilox_workspace_list then vilox_workspace_select with the user's intended project. Explicit project selection is fixed and its device/run permissions are enforced. Discovery does not start the Engine."}
			case "ping":
				result = map[string]any{}
			case "tools/list":
				// An unselected connection exposes bootstrap tools without I/O.
				// A failed selection must remain visible instead of delegating again.
				if s.selectionError != nil {
					rpcErr = mcpRPCError(s.selectionError)
					break
				}
				names := make([]string, 0, len(contracts.Methods))
				for name, info := range contracts.Methods {
					if s.permits(name, info) {
						names = append(names, name)
					}
				}
				sort.Strings(names)
				tools := []any{map[string]any{"name": "vilox_workspace_select", "description": "Explicitly bind this connection to one exact Vilox workspaceId. Use vilox_workspace_list to identify the intended project. A bound connection cannot switch projects.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"workspaceId": map[string]any{"type": "string", "minLength": 1}}, "required": []string{"workspaceId"}, "additionalProperties": false}}}
				for _, name := range names {
					info := contracts.Methods[name]
					tools = append(tools, map[string]any{"name": info.MCP, "description": info.Description, "inputSchema": contracts.MethodSchema(name), "annotations": map[string]any{"readOnlyHint": !info.Mutates, "destructiveHint": name == "device.app.uninstall"}})
				}
				result = map[string]any{"tools": tools}
			case "tools/call":
				name, _ := req.Params["name"].(string)
				args, ok := req.Params["arguments"].(map[string]any)
				if !ok {
					args = map[string]any{}
				}
				if name == "vilox_workspace_select" {
					ws, _ := args["workspaceId"].(string)
					if len(args) != 1 || ws == "" {
						rpcErr = map[string]any{"code": -32602, "message": "vilox_workspace_select requires only an explicit workspaceId"}
						break
					}
					err := s.selectWorkspace(ws)
					result = mcpResult(map[string]any{"workspaceId": s.workspace, "scopeLocked": err == nil, "runAllowed": s.permits("run.start", contracts.Methods["run.start"]), "freezeAllowed": s.permits("case.freeze", contracts.Methods["case.freeze"]), "deviceAllowed": s.permits("manual.open", contracts.Methods["manual.open"]), "networkAllowed": s.permits("network.open", contracts.Methods["network.open"])}, err)
					break
				}
				method := toolMethod(name)
				info, exists := contracts.Methods[method]
				if !exists || toolName(method) != name {
					rpcErr = map[string]any{"code": -32602, "message": "Unknown tool"}
					break
				}
				if method != "studio.status" && method != "workspace.list" && !(contracts.DeviceManagementMethod(method) && s.requested == "" && s.workspace == "") {
					if err := s.ready(); err != nil {
						result = mcpResult(nil, err)
						break
					}
				}
				if !s.permits(method, info) {
					rpcErr = map[string]any{"code": -32602, "message": "Tool not permitted by this connection's project policy"}
					break
				}
				ws, _ := args["workspaceId"].(string)
				if ws != "" && ws != s.workspace {
					rpcErr = map[string]any{"code": -32602, "message": "Workspace outside delegated scope"}
					break
				}
				for key := range args {
					if key != "params" && key != "workspaceId" {
						rpcErr = map[string]any{"code": -32602, "message": "Invalid tool arguments"}
						break
					}
				}
				if rpcErr != nil {
					break
				}
				params, ok := args["params"].(map[string]any)
				if !ok {
					rpcErr = map[string]any{"code": -32602, "message": "params must be an object"}
					break
				}
				c := s.client
				if c == nil && contracts.DeviceManagementMethod(method) {
					var err error
					c, err = s.deviceConnection()
					if err != nil {
						result = mcpResult(nil, err)
						break
					}
				}
				if c == nil {
					var err error
					c, err = s.bootstrap()
					if err != nil {
						result = mcpResult(nil, err)
						break
					}
				}
				body, err := c.Call(context.Background(), method, s.workspace, params)
				result = mcpResult(body, err)
				if err == nil && info.Scope == "device.manage" {
					var op contracts.AppOperation
					if json.Unmarshal(body, &op) == nil && !appOperationSucceeded(op) {
						result.(map[string]any)["isError"] = true
					}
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
				if err := s.ready(); err != nil {
					rpcErr = mcpRPCError(err)
					break
				}
				body, err := s.client.Call(context.Background(), "run.list", s.workspace, map[string]any{})
				if err != nil {
					rpcErr = mcpRPCError(err)
				} else {
					result = map[string]any{"contents": []any{map[string]any{"uri": uri, "mimeType": "application/json", "text": string(body)}}}
				}
			default:
				rpcErr = map[string]any{"code": -32601, "message": "Method not found"}
			}
		}
		out := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != nil {
			out["error"] = rpcErr
		} else {
			out["result"] = result
		}
		if encoder.Encode(out) != nil {
			return 74
		}
		if wasUnbound && s.workspace != "" {
			for _, method := range []string{"notifications/tools/list_changed", "notifications/resources/list_changed"} {
				if encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": method}) != nil {
					return 74
				}
			}
		}
	}
	if scanner.Err() != nil {
		return 74
	}
	return 0
}

func toolName(method string) string {
	return contracts.Methods[method].MCP
}
func toolMethod(name string) string {
	for method, info := range contracts.Methods {
		if info.MCP != "" && info.MCP == name {
			return method
		}
	}
	return ""
}
