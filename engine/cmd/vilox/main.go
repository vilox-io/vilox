package main

import (
	"bufio"
	"bytes"
	"context"
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/privacy"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"golang.org/x/term"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

// Distribution builds set these from the product manifest and source receipt.
var buildVersion = "development"
var buildSourceHash = "unversioned"

func main() { os.Exit(run()) }
func run() int {
	f := flag.NewFlagSet("vilox", flag.ContinueOnError)
	root := f.String("state", client.DefaultRoot(), "state root")
	socket := f.String("socket", "", "UDS endpoint")
	workspace := f.String("workspace", os.Getenv("VILOX_WORKSPACE"), "workspace ID (or explicit VILOX_WORKSPACE)")
	output := f.String("output", "", "new report ZIP path (export command only)")
	if f.Parse(os.Args[1:]) != nil {
		return 64
	}
	args := f.Args()
	if len(args) == 0 {
		fmt.Println("vilox [--state DIR] [--workspace ID] [--output FILE] status|devices|workspaces|rpc METHOD [JSON]|run DEFINITION DEVICE...|report ID|cancel ID|export ID share|export ID full EVIDENCE_ID...|exec COMMAND [ARG...]|mcp|version|secret set NAME")
		return 0
	}
	if *output != "" && args[0] != "export" {
		fmt.Fprintln(os.Stderr, "--output is only valid for the export command")
		return 64
	}
	if args[0] == "version" {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"version": buildVersion, "sourceTreeSha256": buildSourceHash, "protocolVersion": contracts.ProtocolVersion, "schemaHash": contracts.SchemaHash})
		return 0
	}
	if *socket == "" {
		*socket = client.Socket(*root)
	}
	if args[0] == "secret" {
		if len(args) != 3 || args[1] != "set" {
			return 64
		}
		stat, e := os.Stdin.Stat()
		if e != nil || stat.Mode()&os.ModeCharDevice == 0 {
			fmt.Fprintln(os.Stderr, "secret set requires an interactive terminal")
			return 64
		}
		fmt.Fprintln(os.Stderr, "Enter secret (input is not written to logs):")
		secret, e := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if e != nil {
			return 70
		}
		var keys privacy.KeyStore = privacy.Keychain{}

		if e = keys.Set("secret/"+args[2], secret); e != nil {
			fmt.Fprintln(os.Stderr, "Keychain write unavailable")
			return 70
		}
		return 0
	}
	if args[0] == "mcp" {
		return serveMCP(os.Stdin, os.Stdout, func() (*client.Client, error) {
			token, err := client.Credentials(*root, "mcp")
			if err != nil {
				return nil, errors.New("STUDIO_CREDENTIALS_UNAVAILABLE: start the matching Vilox host")
			}
			return client.New(*socket, token), nil
		}, *workspace)
	}
	if args[0] == "exec" {
		token, err := client.Credentials(*root, "cli")
		if err != nil {
			fmt.Fprintln(os.Stderr, "Host credentials unavailable; start the matching host first.")
			return 69
		}
		return runWrightCommand(client.New(*socket, token), *workspace, args[1:])
	}

	method := ""
	params := map[string]any{}
	wait := false
	switch args[0] {
	case "status":
		method = "studio.status"
	case "devices":
		method = "device.list"
		params["refresh"] = true
	case "workspaces":
		method = "workspace.list"
	case "rpc":
		if len(args) < 2 {
			return 64
		}
		method = args[1]
		if len(args) > 2 {
			decoder := json.NewDecoder(bytes.NewReader([]byte(args[2])))
			decoder.UseNumber()
			if decoder.Decode(&params) != nil || decoder.Decode(new(any)) != io.EOF {
				fmt.Fprintln(os.Stderr, "Invalid JSON")
				return 64
			}
		}
	case "run":
		if len(args) < 3 {
			return 64
		}
		method = "run.start"
		params = map[string]any{"definitionHash": args[1], "deviceIds": args[2:], "kind": "regression"}
		wait = true
	case "report", "cancel", "export":
		if len(args) < 2 {
			return 64
		}
		method = map[string]string{"report": "report.get", "cancel": "run.cancel", "export": "report.export"}[args[0]]
		params["runId"] = args[1]
		if args[0] == "export" {
			profile := "share"
			if len(args) > 2 {
				profile = args[2]
			}
			params["profile"] = profile
		}
	default:
		fmt.Fprintln(os.Stderr, "Unknown command")
		return 64
	}
	info, ok := contracts.Methods[method]
	if !ok {
		return 64
	}
	if method == "report.export" && params["profile"] == "full" {
		if args[0] != "export" || len(args) < 4 {
			fmt.Fprintln(os.Stderr, "Use export RUN_ID full EVIDENCE_ID... to select exact raw objects.")
			return 64
		}
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprintln(os.Stderr, "Raw export needs a human in an interactive terminal.")
			return 77
		}
	}
	token, e := client.Credentials(*root, "cli")
	if e != nil {
		fmt.Fprintln(os.Stderr, "Host credentials unavailable; start the matching host first.")
		return 69
	}
	c := client.New(*socket, token)
	if method == "report.export" && params["profile"] == "full" {
		body, err := c.Call(context.Background(), "report.rawExportPlan", *workspace, map[string]any{"runId": params["runId"], "evidenceIds": args[3:]})
		if err != nil {
			writeCLIError(os.Stderr, err)
			return 69
		}
		var plan struct {
			PlanID  string                   `json:"planId"`
			Objects []contracts.EvidenceItem `json:"objects"`
		}
		if json.Unmarshal(body, &plan) != nil || plan.PlanID == "" || len(plan.Objects) == 0 {
			return 70
		}
		fmt.Fprintln(os.Stderr, "本次仅将下列对象以敏感原文明文写入报告包：")
		for _, item := range plan.Objects {
			fmt.Fprintf(os.Stderr, "%s  %s  %s bytes  sha256:%s\n", item.EvidenceID, item.Kind, item.Size, item.Hash)
		}
		fmt.Fprint(os.Stderr, "确认这些对象？输入 YES "+plan.PlanID+": ")
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(answer) != "YES "+plan.PlanID {
			return 3
		}
		params["rawExportPlanId"] = plan.PlanID
	}
	if info.Human {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprintln(os.Stderr, "This method needs a human in an interactive terminal.")
			return 77
		}
		fmt.Fprint(os.Stderr, "确认 "+method+"？输入 YES: ")
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(answer) != "YES" {
			return 3
		}
	}
	result, e := c.Call(context.Background(), method, *workspace, params)
	if e != nil {
		writeCLIError(os.Stderr, e)
		return 69
	}
	if args[0] == "export" {
		path, err := downloadReport(c, *workspace, result, *output)
		if err != nil {
			writeCLIError(os.Stderr, err)
			return 74
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"path": path})
		return 0
	}
	if !wait {
		fmt.Println(string(result))
		return 0
	}
	var r contracts.Run
	if json.Unmarshal(result, &r) != nil {
		return 70
	}
	for {
		result, e = c.Call(context.Background(), "run.status", *workspace, map[string]any{"runId": r.RunID})
		if e != nil {
			writeCLIError(os.Stderr, e)
			return 69
		}
		if json.Unmarshal(result, &r) != nil {
			return 70
		}
		if r.SealedAt != "" {
			fmt.Println(string(result))
			return int(r.Verdict.ExitCode)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

type callErrorView struct {
	*client.CallError
	Message string              `json:"message"`
	Related []*client.CallError `json:"relatedErrors,omitempty"`
}

// Cleanup can fail after an earlier RPC (for example an archive read). Retain
// every original request locator instead of discarding a joined mutation error.
func structuredCallError(err error) *callErrorView {
	var calls []*client.CallError
	var visit func(error)
	visit = func(current error) {
		if current == nil {
			return
		}
		if call, ok := current.(*client.CallError); ok {
			calls = append(calls, call)
			return
		}
		if joined, ok := current.(interface{ Unwrap() []error }); ok {
			for _, cause := range joined.Unwrap() {
				visit(cause)
			}
		} else if wrapped, ok := current.(interface{ Unwrap() error }); ok {
			visit(wrapped.Unwrap())
		}
	}
	visit(err)
	if len(calls) == 0 {
		return nil
	}
	return &callErrorView{CallError: calls[0], Message: err.Error(), Related: calls[1:]}
}

func writeCLIError(output io.Writer, err error) {
	if details := structuredCallError(err); details != nil {
		_ = json.NewEncoder(output).Encode(details)
		return
	}
	fmt.Fprintln(output, err)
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
	allowRun       bool
	allowFreeze    bool
	actions        map[string]bool
}

func (s *mcpConnection) selectWorkspace(workspace string) (err error) {
	if workspace == "" {
		return errors.New("WORKSPACE_REQUIRED: select an exact workspaceId from workspace_list")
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
		return errors.New("STUDIO_SCHEMA_MISMATCH: install matching Vilox host and plugin artifacts")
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
	delegated := client.New(root.Socket, credential.Token)
	delegated.HTTP = root.HTTP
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
	mcp, _ := policy.Policy["mcp"].(map[string]any)
	s.client, s.workspace = delegated, workspace
	canRun := false
	for _, scope := range credential.Scopes {
		if scope == "run" {
			canRun = true
		}
	}
	s.allowRun, s.allowFreeze = canRun && mcp["run"] == true, canRun && mcp["freeze"] == true
	s.actions = map[string]bool{}
	if actions, ok := mcp["actions"].([]any); ok && canRun {
		for _, action := range actions {
			name, _ := action.(string)
			if info, exists := contracts.Methods[name]; exists && info.Scope == "run" && !info.Human {
				s.actions[name] = true
			}
		}
	}
	return nil
}
func (s *mcpConnection) ready() error {
	if s.selectionError != nil {
		return s.selectionError
	}
	if s.workspace == "" && s.requested != "" {
		return s.selectWorkspace(s.requested)
	}
	if s.workspace == "" {
		return errors.New("MCP_WORKSPACE_REQUIRED: call workspace_list then workspace_select with the intended project")
	}
	return nil
}
func (s *mcpConnection) permits(name string, info contracts.MethodInfo) bool {
	if name == "case.save" || name == "case.collect" || name == "case.planDraft" || name == "case.tryDraft" {
		return false
	}
	if name == "studio.status" || name == "workspace.list" {
		return true
	}
	if s.workspace == "" {
		return false
	}
	if name == "case.freeze" {
		return s.allowFreeze
	}
	if info.Human {
		return false
	}
	return info.Scope == "view" || info.Scope == "run" && s.allowRun && name == "verification.submit"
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
		notifySelection := false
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
				result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{"listChanged": true}, "resources": map[string]any{"listChanged": true}}, "serverInfo": map[string]any{"name": "vilox", "version": buildVersion}, "instructions": "Use workspace_list then workspace_select with the user's intended project. Selection is explicit and fixed for this connection. No project is inferred from cwd. Host or policy errors are surfaced without fallback."}
			case "ping":
				result = map[string]any{}
			case "tools/list":
				// An unselected connection exposes bootstrap tools without I/O.
				// A failed selection must remain visible instead of delegating again.
				if s.selectionError != nil || s.requested != "" && s.workspace == "" {
					if err := s.ready(); err != nil {
						rpcErr = mcpRPCError(err)
						break
					}
				}
				names := make([]string, 0, len(contracts.Methods))
				for name, info := range contracts.Methods {
					if s.permits(name, info) {
						names = append(names, name)
					}
				}
				sort.Strings(names)
				tools := []any{map[string]any{"name": "workspace_select", "description": "Explicitly bind this MCP connection to one exact Vilox workspaceId; the host enforces project policy. Use workspace_list to identify the user's intended project. A bound connection cannot switch projects.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"workspaceId": map[string]any{"type": "string", "minLength": 1}}, "required": []string{"workspaceId"}, "additionalProperties": false}}}
				for _, name := range names {
					info := contracts.Methods[name]
					tools = append(tools, map[string]any{"name": toolName(name), "description": name + " via authoritative Vilox host; policy enforced by host", "inputSchema": contracts.MethodSchema(name), "annotations": map[string]any{"readOnlyHint": !info.Mutates}})
				}
				result = map[string]any{"tools": tools}
			case "tools/call":
				name, _ := req.Params["name"].(string)
				args, ok := req.Params["arguments"].(map[string]any)
				if !ok {
					args = map[string]any{}
				}
				if name == "workspace_select" {
					ws, _ := args["workspaceId"].(string)
					if len(args) != 1 || ws == "" {
						rpcErr = map[string]any{"code": -32602, "message": "workspace_select requires only an explicit workspaceId"}
						break
					}
					wasUnbound := s.workspace == ""
					err := s.selectWorkspace(ws)
					notifySelection = wasUnbound && err == nil
					result = mcpResult(map[string]any{"workspaceId": s.workspace, "scopeLocked": err == nil, "runAllowed": s.allowRun, "freezeAllowed": s.allowFreeze}, err)
					break
				}
				method := toolMethod(name)
				info, exists := contracts.Methods[method]
				if !exists || toolName(method) != name {
					rpcErr = map[string]any{"code": -32602, "message": "Unknown tool"}
					break
				}
				if method != "studio.status" && method != "workspace.list" {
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
		if notifySelection {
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
	if method == "report.brief" {
		return "create_fix_brief"
	}
	return strings.ReplaceAll(method, ".", "_")
}
func toolMethod(name string) string {
	if name == "create_fix_brief" {
		return "report.brief"
	}
	return strings.ReplaceAll(name, "_", ".")
}
