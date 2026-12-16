# Go command plugin SDK

`sdk/plugin` is the standard-library command SDK for Vilox Go plugins. It
implements the Engine's command framing: one JSON object on standard input,
one JSON object on standard output, and diagnostics on standard error.

The module requires Go 1.26 or newer. Plugins build as ordinary executables. Its only Vilox dependency is
`github.com/vilox-io/vilox/sdk/types`, which supplies the RPC byte limits and
also depends only on the standard library.

## Create and build a plugin

Run these commands from the directory that will contain the new plugin.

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

Declare the same command names in `plugin.json`:

```json
"commands": [
  {"name": "echo"},
  {"name": "greet user"}
]
```

Each action's `command` field uses the same space-separated name. The Engine
starts the binary with those command words as arguments. For example:

- `"echo"` is invoked with `args = []string{"echo"}`.
- `"greet user"` is invoked with `args = []string{"greet", "user"}`.

`Commands.Run` joins `args` with single spaces, so every key in `Commands` must
match a declared command name exactly.

## Protocol

- **Input:** exactly one JSON object on stdin. Arrays, scalars, `null`, empty
  input, multiple objects, and trailing data are rejected. The limit is
  `types.RPCRequestBytes` (64 MiB in the current contract).
- **Output:** one JSON object on stdout followed by a newline. A nil result,
  encoding error, or output larger than `types.RPCResponseBytes` (64 MiB in the
  current contract) fails without writing a result.
- **Diagnostics:** return an error or write diagnostics to stderr. Handlers
  must not write logs or errors to stdout because stdout carries only the JSON
  result.
- **Numbers:** input numbers are decoded as `json.Number`, not `float64`.
  Returning them unchanged preserves large integers and decimal precision.
- **Exit status:** `Commands.Main` exits 0 on success. On failure it prints the
  error to stderr and exits 1.
- **Cancellation:** `Commands.Main` cancels the handler context on `SIGINT` or
  `SIGTERM`. The Engine cancels a running command with `SIGTERM` and waits only
  briefly, so blocking handlers must observe `ctx.Done()` and return promptly,
  normally returning `ctx.Err()` or an error wrapping it.
- **Routing:** unknown commands and nil handlers fail with `unknown command`
  before stdin is read.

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
to `out`. `Commands.Main` reports that error on stderr. A write error from
`out` is returned directly.

## Author build

Plugin authors keep their own Go module. Add the SDK at the release tag they
target:

```sh
GOWORK=off go get github.com/vilox-io/vilox@v0.4.0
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
