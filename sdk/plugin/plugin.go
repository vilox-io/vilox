// Package plugin implements the command protocol shared by Vilox Go plugins.
//
// A command plugin is an ordinary executable. Vilox starts it with the words
// of a declared command, writes one JSON object to standard input, and reads
// one JSON object from standard output. Diagnostics belong on standard error.
package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/vilox-io/vilox/sdk/types"
)

// Object is one JSON object exchanged with Vilox.
type Object = map[string]any

// ErrorCode is a stable, non-sensitive identifier for an action failure.
// The host can report this code without passing arbitrary stderr to callers.
type ErrorCode string

func (code ErrorCode) Error() string { return string(code) }

// Handler executes one command. Main cancels the context on SIGINT or
// SIGTERM; handlers must observe the context and return promptly.
type Handler func(context.Context, Object) (Object, error)

// Commands maps space-separated command words, exactly as declared in
// plugin.json, to their handlers.
type Commands map[string]Handler

// CheckFields rejects unknown top-level keys, including case variants.
// Handlers still check required values and their types.
func CheckFields(input Object, allowed ...string) error {
	for name := range input {
		if !slices.Contains(allowed, name) {
			return ErrorCode("PLUGIN_COMMAND_INPUT_INVALID")
		}
	}
	return nil
}

// EndpointAddress reads the TCP address injected for a declared deviceEndpoints
// name. The host owns the connection route for the duration of the invocation.
func EndpointAddress(input Object, name string) (string, error) {
	endpoints, _ := input["endpoints"].(Object)
	entry, ok := endpoints[name]
	if !ok || name == "" {
		return "", ErrorCode("PLUGIN_DEVICE_ENDPOINT_MISSING")
	}
	endpoint, _ := entry.(Object)
	address, _ := endpoint["address"].(string)
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if endpoint["protocol"] != "tcp" || err != nil || host == "" || portErr != nil || number == 0 {
		return "", ErrorCode("PLUGIN_DEVICE_ENDPOINT_INVALID")
	}
	return address, nil
}

// Main runs the command selected by os.Args with standard input and output.
// Errors are written only to standard error, and the process exits with
// status 1 when Run fails.
func (c Commands) Main() {
	Main(func(ctx context.Context) error {
		args := os.Args[1:]
		if len(args) > 1 && args[len(args)-1] == "--stdio-v1" {
			return c.Serve(ctx, args[:len(args)-1], os.Stdin, os.Stdout)
		}
		return c.Run(ctx, args, os.Stdin, os.Stdout)
	})
}

// Main shares signal cancellation, diagnostics and exit status across standard
// commands and custom argv or streaming protocols. The callback owns framing.
func Main(run func(context.Context) error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		var code ErrorCode
		if errors.As(err, &code) {
			fmt.Fprintln(os.Stderr, "VILOX_PLUGIN_ERROR="+string(code))
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

// Run dispatches one command from args. Command words are joined with single
// spaces to match the name declared in plugin.json.
//
// Run reads at most types.RPCRequestBytes from in and requires exactly one JSON
// object. JSON numbers are decoded as json.Number so precision is preserved.
// On success it writes one JSON object to out, within types.RPCResponseBytes,
// and returns nil. Validation, handler, encoding, and size errors are returned
// without writing a result to out.
func (c Commands) Run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	return c.RunWithLimits(ctx, args, in, out, Limits{})
}

// Limits can narrow the host byte budgets. Zero uses the protocol maximum.
type Limits struct {
	InputBytes  int
	OutputBytes int
}

// RunWithLimits runs a standard command with plugin-specific byte limits.
func (c Commands) RunWithLimits(ctx context.Context, args []string, in io.Reader, out io.Writer, limits Limits) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	handler, ok := c[strings.Join(args, " ")]
	if !ok || handler == nil {
		return errors.New("unknown command")
	}
	if limits.InputBytes < 0 || limits.OutputBytes < 0 || limits.InputBytes > types.RPCRequestBytes || limits.OutputBytes > types.RPCResponseBytes {
		return errors.New("invalid command limits")
	}
	if limits.InputBytes == 0 {
		limits.InputBytes = types.RPCRequestBytes
	}
	if limits.OutputBytes == 0 {
		limits.OutputBytes = types.RPCResponseBytes
	}
	data, err := io.ReadAll(io.LimitReader(in, int64(limits.InputBytes)+1))
	if err != nil {
		return err
	}
	if len(data) > limits.InputBytes {
		return errors.New("input too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var input Object
	if err := decoder.Decode(&input); err != nil || input == nil {
		return errors.New("expected one JSON object")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return errors.New("expected one JSON object")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	result, err := handler(ctx, input)
	if err != nil {
		return err
	}
	if result == nil {
		return errors.New("missing result")
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(result); err != nil {
		return err
	}
	if encoded.Len() > limits.OutputBytes {
		return errors.New("output too large")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = out.Write(encoded.Bytes())
	return err
}

// Serve handles correlated NDJSON frames serially. A malformed request or
// handler failure ends the session so subsequent frames cannot be misrouted.
func (c Commands) Serve(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), types.RPCRequestBytes+128)
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	for scanner.Scan() {
		var request struct {
			ID    uint64          `json:"id"`
			Input json.RawMessage `json:"input"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || request.ID == 0 {
			return errors.New("invalid stdio request")
		}
		var result bytes.Buffer
		if err := c.Run(ctx, args, bytes.NewReader(request.Input), &result); err != nil {
			return err
		}
		if err := encoder.Encode(struct {
			ID     uint64          `json:"id"`
			Result json.RawMessage `json:"result"`
		}{request.ID, result.Bytes()}); err != nil {
			return err
		}
	}
	return scanner.Err()
}
