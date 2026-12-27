# Go command plugin SDK

`sdk/plugin` is the standard-library command SDK for Vilox Go plugins. It
implements the standard single-object command framing: one JSON object on
standard input, one JSON object on standard output, and diagnostics on standard
error. It does not implement the separate `descriptor` argv protocol or JSONL
decoder stream protocol.

The module requires Go 1.26 or newer. Plugins build as ordinary executables. Its only Vilox dependency is
`github.com/vilox-io/vilox/sdk/types`, which supplies the RPC byte limits and
also depends only on the standard library.

## Create and build a plugin

Use a released CLI so the generated SDK dependency resolves to a published
Go module tag. Run these commands from the parent of the new plugin directory.

```sh
vilox plugin create hello-world
cd hello-world
GOWORK=off go mod tidy
GOWORK=off go mod vendor
vilox plugin check .
vilox plugin build .
```

The check validates the source manifest. The build prints a package path
for local installation. Commit the module files and vendor directory with
the source so an installer with the required toolchain can build offline.

## Minimal plugin

```go
package main

import (
	"context"
	"errors"

	"github.com/vilox-io/vilox/sdk/plugin"
)

func main() {
	plugin.Commands{
		"echo":       echo,
		"greet user": greetUser,
	}.Main()
}

func echo(_ context.Context, input plugin.Object) (plugin.Object, error) {
	return plugin.Object{"echo": input}, nil
}

func greetUser(_ context.Context, input plugin.Object) (plugin.Object, error) {
	name, ok := input["name"].(string)
	if !ok {
		return nil, errors.New("name must be a string")
	}
	return plugin.Object{"message": "hello " + name}, nil
}
```

Merge the following field into `plugin.json` to declare the command names.

```json
{
  "commands": [
    {"name": "echo"},
    {"name": "greet user"}
  ]
}
```

For a standard command, each action's `command` field uses the same
space-separated name. The Engine starts the binary with those command words as
arguments. For example:

- `"echo"` is invoked with `args = []string{"echo"}`.
- `"greet user"` is invoked with `args = []string{"greet", "user"}`.

`Commands.Run` joins `args` with single spaces, so every key in `Commands` must
match a declared command name exactly. It does not parse command-line options,
pass argv to handlers, accept empty stdin, or handle JSONL.

## Standard commands and separate protocols

`Commands.Run` handles only the standard single-JSON-object command protocol.
The manifest `descriptor` and decoder `streamCommand` commands are independent
protocols. Declare their command names in `plugin.json`'s `commands` list, then
dispatch them in `main` from `os.Args` before calling `Commands.Main`. Do not
register them in `plugin.Commands`.

The `descriptor` command receives the declared command words followed by
`--commit <sha>` and empty stdin. For a declared command `"descriptor"`, the
Engine passes `args = []string{"descriptor", "--commit", sha}` and no input.
The command must write one JSON object `{"file": "<path>"}` to stdout, where
`<path>` points to the protocol descriptor file for that commit.
`Commands.Run` cannot handle it because it joins all arguments into
`"descriptor --commit <sha>"` to select a handler and still requires one JSON
object on stdin.

A `streamCommand` in `decoders[]` is started with `strings.Fields(streamCommand)`
as argv, for example `[]string{"stream", "decode"}`. The host then exchanges
JSONL, one JSON object per line. It sends `init`, `chunk`, and `end` requests
defined by `sdk/stream.DecoderStreamRequest` and reads one
`sdk/stream.DecoderStreamResponse` per line. The process should exit after
writing the terminal response. `sdk/stream` supplies the frame types and
`DecoderStreamCursor` continuity helpers, not a process dispatcher.
`Commands.Run` cannot handle a multi-line JSONL stream.

The following replaces `main` from the minimal plugin, keeps its `echo` and
`greetUser` handlers, and adds the descriptor branch using only the standard
library and `sdk/plugin`:

```go
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/vilox-io/vilox/sdk/plugin"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "descriptor" {
		if err := runDescriptor(os.Args[2:]); err != nil {
			reportError(err)
		}
		return
	}
	plugin.Commands{
		"echo":       echo,
		"greet user": greetUser,
	}.Main()
}

func runDescriptor(args []string) error {
	flags := flag.NewFlagSet("descriptor", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	commit := flags.String("commit", "", "source commit")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *commit == "" || flags.NArg() != 0 {
		return errors.New("descriptor requires --commit <sha>")
	}
	file, err := filepath.Abs(filepath.Join("descriptors", *commit+".pb"))
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]string{"file": file})
}

func reportError(err error) {
	var code plugin.ErrorCode
	if errors.As(err, &code) {
		fmt.Fprintln(os.Stderr, "VILOX_PLUGIN_ERROR="+string(code))
	} else {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(1)
}
```

If the descriptor command uses multiple words, match all of its declared words
before parsing `--commit`. Any command that needs its own options or a non-object
stdin must use the same `main` dispatch pattern. The `streamCommand` branch
needs its own JSONL read/write loop instead of `Commands.Main`.

## Protocol

`Commands.Run` handles only standard single-object commands.

- **Input:** exactly one JSON object on stdin. Arrays, scalars, `null`, empty
  input, multiple objects, and trailing data are rejected. Command-line options
  are not parsed, and argv is not passed to handlers. The limit is
  `types.RPCRequestBytes` (64 MiB in the current contract).
- **Output:** one JSON object on stdout followed by a newline. A nil result,
  encoding error, or output larger than `types.RPCResponseBytes` (64 MiB in the
  current contract) fails without writing a result.
- **Diagnostics:** handlers must not write logs or errors to stdout because
  stdout carries only the JSON result. `Commands.Main` writes errors to stderr.
  `Commands.Run` returns errors without printing them or exiting.
- **Numbers:** input numbers are decoded as `json.Number`, not `float64`.
  Returning them unchanged preserves large integers and decimal precision.
- **Exit status:** `Commands.Main` exits 0 on success. On failure it writes the
  error or error-code marker to stderr and exits 1. Custom dispatch is
  responsible for its own exit status and stderr output.
- **Cancellation:** `Commands.Main` cancels the handler context on `SIGINT` or
  `SIGTERM`. The Engine cancels a running command with `SIGTERM` and waits only
  briefly, so blocking handlers must observe `ctx.Done()` and return promptly,
  normally returning `ctx.Err()` or an error wrapping it.
- **Routing:** unknown commands and nil handlers fail with `unknown command`
  before stdin is read.

### ErrorCode

`plugin.ErrorCode` is a stable, non-sensitive failure code for a plugin action.
Return `plugin.ErrorCode("YOUR_CODE")` or an error wrapping it from a standard
handler. When `Commands.Main` receives that error, it writes exactly one stderr
line, `VILOX_PLUGIN_ERROR=YOUR_CODE`, and exits with status 1. It writes the
plain error text for any other error.

The Engine checks captured stderr when a plugin process exits non-zero. It
recognizes the code only when the complete captured stderr matches
`^VILOX_PLUGIN_ERROR=([A-Z][A-Z0-9_]{1,95})\n?$`. The code must begin with an
uppercase letter, contain only uppercase letters, digits, and underscores, and
be 2 to 96 characters long. Do not write any other stderr output during that
invocation. On a match, the Engine reports its generic process failure code
(for example `PLUGIN_COMMAND_EXECUTION_FAILED`) and exposes the plugin code as
its detail. Any additional stderr byte prevents recognition and leaves only the
generic failure code, or the stderr-truncated code when stderr exceeds the
64 KiB capture limit. `Commands.Run` does not print or exit, so an embedding
caller decides how to report the returned error. A custom `descriptor` or JSONL
dispatcher that bypasses `Commands.Main` must write the same single marker line
to stderr and exit non-zero itself for the Engine to recognize its `ErrorCode`.

## Embedding and direct calls

`Commands.Run(ctx, args, in, out)` runs the same protocol without reading
process arguments or installing signal handlers:

```go
var out bytes.Buffer
err := commands.Run(
	ctx,
	[]string{"greet", "user"},
	strings.NewReader(`{"name":"Ada"}`),
	&out,
)
```

On success, `out` contains one JSON object and `Run` returns nil. Validation,
handler, encoding, and size failures return an error without writing a result
to `out`. Direct callers must dispatch any `descriptor` or JSONL commands
themselves. `Commands.Main` reports the returned error on stderr using the
`ErrorCode` rules above. A write error from `out` is returned directly.

## Author build

Plugin authors keep their own Go module. Add the SDK at the release tag they
target:

```sh
GOWORK=off go get github.com/vilox-io/vilox@v0.6.4
GOWORK=off go mod tidy
GOWORK=off go mod vendor
```

`go.mod` and `vendor/modules.txt` must pin `github.com/vilox-io/vilox` to
the published release tag. A `replace` directive for this module or a local
checkout path is invalid.

The Engine builds source plugins offline with `CGO_ENABLED=0`,
`GOFLAGS=-mod=vendor`, `GOWORK=off`, `GOPROXY=off`, and
`GOTOOLCHAIN=local`. Commit `go.mod`, `go.sum`, and the generated `vendor/`
tree, including `vendor/modules.txt`, with the plugin source.
