package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/errs"
	"dev.vilox/engine/internal/mcpserver"
)

// mcpCLIEntry pairs the CLI spelling with the MCP tool and its canonical
// description. Both sides are projections of the same mcpserver catalog.
type mcpCLIEntry struct {
	Command     string
	Tool        string
	Description string
}

func mcpCLICommands() []mcpCLIEntry {
	tools := mcpserver.Catalog()
	commands := make([]mcpCLIEntry, 0, len(tools))
	for _, tool := range tools {
		name := strings.TrimPrefix(tool.Name, "vilox_")
		name = strings.ReplaceAll(name, "_", "-")
		commands = append(commands, mcpCLIEntry{Command: name, Tool: tool.Name, Description: tool.Description})
	}
	return commands
}

func mcpCLICommandFor(name string) (mcpCLIEntry, bool) {
	for _, command := range mcpCLICommands() {
		if command.Command == name {
			return command, true
		}
	}
	return mcpCLIEntry{}, false
}

func isMCPJSONArg(arg string) bool {
	return arg == "--json" || strings.HasPrefix(arg, "--json=")
}

// Existing catalog commands keep their established spelling. A tool-named
// command enters the MCP-equivalent path when --json immediately follows the
// command, so commands such as "workspace list" remain unchanged.
func mcpCLISelected(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if _, ok := mcpCLICommandFor(args[0]); !ok {
		return false
	}
	if len(args) > 1 && isMCPJSONArg(args[1]) {
		return true
	}
	method, _ := catalogMethod(args)
	return method == ""
}

func parseMCPCLIArgs(args []string) (map[string]any, error) {
	raw, found := "", false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			if found {
				return nil, errors.New("--json may be supplied only once")
			}
			if i+1 == len(args) {
				return nil, errors.New("--json requires a JSON object or @file")
			}
			raw, found = args[i+1], true
			i++
		case strings.HasPrefix(arg, "--json="):
			if found {
				return nil, errors.New("--json may be supplied only once")
			}
			raw, found = strings.TrimPrefix(arg, "--json="), true
		default:
			return nil, fmt.Errorf("unknown argument: %s; use --json '<arguments>' or --json @file", arg)
		}
	}
	if !found || raw == "" {
		return nil, errors.New("--json '<arguments>' or --json @file is required")
	}
	body := []byte(raw)
	if strings.HasPrefix(raw, "@") {
		path := strings.TrimPrefix(raw, "@")
		if path == "" {
			return nil, errors.New("@file requires a path")
		}
		var err error
		body, err = os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("--json could not read %s", path)
		}
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	var params map[string]any
	if decoder.Decode(&params) != nil || decoder.Decode(new(any)) != io.EOF || params == nil {
		return nil, errors.New("--json requires exactly one JSON object")
	}
	return params, nil
}

func mcpCLICommand(root, socket, workspace string, args []string, stdout io.Writer) int {
	if len(args) == 0 {
		return 64
	}
	command, ok := mcpCLICommandFor(args[0])
	if !ok {
		fmt.Fprintln(stdout, `{"error":{"code":-32602,"message":"Unknown tool"}}`)
		return 64
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	bootstrap := func(ctx context.Context) (*client.Client, error) {
		return connectEngineContext(ctx, root, socket, true)
	}
	return executeMCPCLI(ctx, bootstrap, workspace, command.Tool, args[1:], stdout)
}

func executeMCPCLI(ctx context.Context, bootstrap func(context.Context) (*client.Client, error), workspace, tool string, args []string, stdout io.Writer) int {
	argsObject, err := parseMCPCLIArgs(args)
	if err != nil {
		writeMCPCLIError(stdout, -32700, err.Error())
		return 64
	}
	connection := &mcpConnection{bootstrap: bootstrap, requested: workspace}
	defer connection.close()
	if connection.requested == "" {
		if requested, _ := argsObject["workspaceId"].(string); requested != "" {
			connection.requested = requested
		}
	}
	value, toolErr, rpcErr, failed := connection.callTool(ctx, tool, argsObject, func() {})
	if rpcErr != nil {
		writeMCPCLIError(stdout, rpcErr["code"], fmt.Sprint(rpcErr["message"]))
		return mcpCLIRPCExit(rpcErr["code"])
	}
	if toolErr != nil {
		code := mcpCLIErrorCode(toolErr)
		writeMCPCLIError(stdout, code, toolErr.Error())
		return cliErrorExit(toolErr)
	}
	if err := writeMCPCLIValue(stdout, value); err != nil {
		writeMCPCLIError(stdout, "OUTPUT_FAILED", err.Error())
		return 74
	}
	if failed {
		return 1
	}
	return 0
}

func writeMCPCLIError(output io.Writer, code any, message string) {
	_ = json.NewEncoder(output).Encode(map[string]any{"error": map[string]any{"code": code, "message": message}})
}

func writeMCPCLIValue(output io.Writer, value any) error {
	if raw, ok := value.(json.RawMessage); ok {
		if !json.Valid(raw) {
			return errors.New("tool result was not valid JSON")
		}
		if _, err := output.Write(raw); err != nil {
			return err
		}
		_, err := io.WriteString(output, "\n")
		return err
	}
	return json.NewEncoder(output).Encode(value)
}

func mcpCLIErrorCode(err error) string {
	if details := structuredCallError(err); details != nil {
		return details.APIError.Code
	}
	if code := errs.CodeOf(err); code != "" {
		return code
	}
	if errors.Is(err, context.Canceled) {
		return "CANCELLED"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "TIMEOUT"
	}
	return "TOOL_FAILED"
}

func mcpCLIRPCExit(code any) int {
	number, _ := code.(int)
	switch number {
	case -32700, -32600, -32601, -32602:
		return 64
	case -32800:
		return 130
	default:
		return 69
	}
}
