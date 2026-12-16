// Package plugin implements the command protocol shared by Vilox Go plugins.
//
// A command plugin is an ordinary executable. Vilox starts it with the words
// of a declared command, writes one JSON object to standard input, and reads
// one JSON object from standard output. Diagnostics belong on standard error.
package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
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

// Main runs the command selected by os.Args with standard input and output.
// Errors are written only to standard error, and the process exits with
// status 1 when Run fails.
func (c Commands) Main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := c.Run(ctx, os.Args[1:], os.Stdin, os.Stdout)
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
	handler, ok := c[strings.Join(args, " ")]
	if !ok || handler == nil {
		return errors.New("unknown command")
	}
	data, err := io.ReadAll(io.LimitReader(in, types.RPCRequestBytes+1))
	if err != nil {
		return err
	}
	if len(data) > types.RPCRequestBytes {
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
	if encoded.Len() > types.RPCResponseBytes {
		return errors.New("output too large")
	}
	_, err = out.Write(encoded.Bytes())
	return err
}
