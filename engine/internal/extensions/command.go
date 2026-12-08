package extensions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

// RunCommand executes one command declared by a CLI plugin and returns its JSON
// object result. The registry version and package lease cover the process.
func (m Manager) RunCommand(ctx context.Context, id, version, command string, input []byte) (Installed, map[string]any, error) {
	p, stdout, err := m.RunDeclared(ctx, id, version, command, nil, input)
	if err != nil {
		return p, nil, err
	}
	var output map[string]any
	decoder := json.NewDecoder(bytes.NewReader(stdout))
	decoder.UseNumber()
	if err := decoder.Decode(&output); err != nil || output == nil || decoder.Decode(new(any)) != io.EOF {
		return p, nil, errors.New("PLUGIN_COMMAND_OUTPUT_INVALID")
	}
	return p, output, nil
}

// RunDeclared executes one declared command with optional argv arguments and
// returns raw stdout. Callers construct arguments from validated values; stdin
// remains the JSON contract shared with RunCommand.
func (m Manager) RunDeclared(ctx context.Context, id, version, command string, args []string, input []byte) (Installed, []byte, error) {
	if len(input) > contracts.RPCRequestBytes {
		return Installed{}, nil, errors.New("PLUGIN_COMMAND_INPUT_TOO_LARGE")
	}
	var p Installed
	var release func()
	var err error
	if version != "" {
		p, release, err = m.acquireVersion(id, version, false)
	} else {
		p, release, err = m.Acquire(id)
	}
	if err != nil {
		return Installed{}, nil, err
	}
	defer release()
	declared := false
	for _, candidate := range p.Commands {
		if candidate.Name == command {
			declared = true
			break
		}
	}
	if !declared {
		return p, nil, errors.New("PLUGIN_COMMAND_NOT_DECLARED")
	}
	output, err := m.execute(ctx, p, append(strings.Fields(command), args...), input, processCodes{
		outputTooLarge:  "PLUGIN_COMMAND_OUTPUT_TOO_LARGE",
		stderrTruncated: "PLUGIN_COMMAND_STDERR_TRUNCATED",
		cancelled:       "PLUGIN_COMMAND_CANCELLED",
		deadline:        "PLUGIN_COMMAND_DEADLINE_EXCEEDED",
		failed:          "PLUGIN_COMMAND_EXECUTION_FAILED",
	})
	if err != nil {
		return p, nil, err
	}
	return p, output, nil
}
