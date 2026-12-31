package extensions

import (
	"context"
	"errors"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

// RunCommand executes one command declared by a CLI plugin and returns its JSON
// object result. The selected registry version covers the process.
func (e Executor) RunCommand(ctx context.Context, id, version, command string, input []byte) (Installed, map[string]any, error) {
	p, stdout, err := e.RunDeclared(ctx, id, version, command, nil, input)
	if err != nil {
		return p, nil, err
	}
	var output map[string]any
	if contracts.DecodeJSON(stdout, &output) != nil || output == nil {
		return p, nil, errors.New("PLUGIN_COMMAND_OUTPUT_INVALID")
	}
	return p, output, nil
}

// RunDeclared executes one declared command with optional argv arguments and
// returns raw stdout. Callers construct arguments from validated values; stdin
// remains the JSON contract shared with RunCommand.
func (e Executor) RunDeclared(ctx context.Context, id, version, command string, args []string, input []byte) (Installed, []byte, error) {
	if len(input) > contracts.RPCRequestBytes {
		return Installed{}, nil, errors.New("PLUGIN_COMMAND_INPUT_TOO_LARGE")
	}
	p, err := e.VerifiedVersion(id, version)
	if err != nil {
		return Installed{}, nil, err
	}
	var declared *Command
	for i := range p.Commands {
		if p.Commands[i].Name == command {
			declared = &p.Commands[i]
			break
		}
	}
	if declared == nil {
		return p, nil, errors.New("PLUGIN_COMMAND_NOT_DECLARED")
	}
	if declared.Stdio && e.Processes != nil && len(args) == 0 {
		output, err := e.Processes.call(ctx, e, p, command, input)
		return p, output, err
	}
	output, err := e.execute(ctx, p, append(strings.Fields(command), args...), input, commandCodes)
	if err != nil {
		return p, nil, err
	}
	return p, output, nil
}

var commandCodes = processCodes{
	outputTooLarge: "PLUGIN_COMMAND_OUTPUT_TOO_LARGE", stderrTruncated: "PLUGIN_COMMAND_STDERR_TRUNCATED",
	cancelled: "PLUGIN_COMMAND_CANCELLED", deadline: "PLUGIN_COMMAND_DEADLINE_EXCEEDED", failed: "PLUGIN_COMMAND_EXECUTION_FAILED",
}
