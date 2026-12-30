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

The check retains the source manifest and reports the CLI product version,
the root SDK requirement from `go.mod` (when present), and compatibility of
`minProtocol` with the host protocol. The plugin's own `version` and manifest
`schemaVersion` remain at the top level. The build prints a package path
for local installation. Commit the module files and vendor directory with
the source so an installer with the required toolchain can build offline.

## Action input and results

`vilox plugin check .` lists each action under `check.actions[<id>]`. Use
`authorFields` and `requiredAuthorFields` for caller input and `hostFields` for
reserved names. The original `actions[].input` contains the full schema.
Declare fields consumed by callers in `output.properties` and list mandatory
ones in `output.required`. Without an output schema the result can be any JSON
object. Check validates command references. Invoke the built command to check
handler registration and actual results.

The Engine populates a declared `device` property and supplies
`descriptorBase64` for bound protobuf resources before input validation.
Declare TCP routes in the action's `deviceEndpoints`, for example
`[{"name":"service","protocol":"tcp","port":8080}]`. Supply `deviceId` and
`appId` on the invocation. The Engine adds `endpoints` after validation.
Read the route with `address, err := plugin.EndpointAddress(input, "service")`
and use the address only during the current call. The Engine closes the route.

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
	if err := plugin.CheckFields(input, "name"); err != nil {
		return nil, err
	}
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
use `plugin.Main` to share signal cancellation, error reporting and exit
status. Dispatch their argv before calling `Commands.Run` for ordinary commands.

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
writing the terminal response, including an early terminal on init or chunk.
The host stops sending frames and rejects further output. Use the frame types
and `DecoderStreamCursor` in `sdk/stream` in your own JSONL loop.

The following replaces `main` from the minimal plugin, keeps its `echo` and
`greetUser` handlers, and adds the descriptor branch using only the standard
library and `sdk/plugin`:

```go
package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"github.com/vilox-io/vilox/sdk/plugin"
)

func main() {
	commands := plugin.Commands{"echo": echo, "greet user": greetUser}
	plugin.Main(func(ctx context.Context) error {
		args := os.Args[1:]
		if len(args) > 0 && args[0] == "descriptor" {
			return runDescriptor(args[1:])
		}
		return commands.Run(ctx, args, os.Stdin, os.Stdout)
	})
}

func runDescriptor(args []string) error {
	if len(args) != 2 || args[0] != "--commit" || !regexp.MustCompile("^[0-9a-f]{4,64}$").MatchString(args[1]) {
		return errors.New("descriptor requires --commit <sha>")
	}
	file, err := filepath.Abs(filepath.Join("descriptors", args[1]+".pb"))
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]string{"file": file})
}
```

If the descriptor command uses multiple words, match all of its declared words
before parsing `--commit`. Any command that needs its own options or a non-object
stdin must use the same `main` dispatch pattern. The `streamCommand` branch
needs its own JSONL read/write loop instead of `Commands.Main`.

For a smaller command budget use `commands.RunWithLimits(ctx, args, os.Stdin,
os.Stdout, plugin.Limits{InputBytes: 4 << 20})`. A zero limit uses the host
maximum. Output limits include the trailing newline. `plugin.CheckFields`
checks exact top-level keys, including any host fields received by the handler.
Check types, nested fields and required values in the handler.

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
- **Exit status:** `Commands.Main` and `plugin.Main` exit 0 on success. On failure
  they write the error or error-code marker to stderr and exit 1.
- **Cancellation:** Both entry points cancel the context on `SIGINT` or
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
caller decides how to report the returned error. Return the error to
`plugin.Main` for the same behavior in descriptor and JSONL handlers.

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

Plugin authors keep their own Go module. Once the matching release tag is
published, use the SDK version pinned by `vilox plugin create`.

```sh
GOWORK=off go get github.com/vilox-io/vilox@v0.6.9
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

## Resident commands and vision providers

Set `stdio: true` on an individual command to support the Engine's managed
`--stdio-v1` transport. `Commands.Main` handles this argument automatically.
The original one-shot command remains available. Each UTF-8 JSON line carries
`{"id":1,"input":{}}` and receives `{"id":1,"result":{}}`. Diagnostics go to
stderr. The host serializes each session and bounds the pool to two processes.
Cancellation, a broken response or a deadline ends the session. The next call
can start a fresh process. Idle sessions expire after two minutes.

A read action may declare `provides: {"id":"vision.template","version":1}`
or an OCR offer with `id` set to `vision.ocr` and a SHA-256 `modelDigest`.
Declare `matchRange` only when word boxes are available. Use provider
parameters for frozen configuration. Vision actions receive a base64 PNG
in `screenshot`, optional frame identifiers, `parameters` and `matchRange`.
Template operations also include `template` and `options`. OCR accepts a
pixel `region`. Results conform to VisionTemplateResult or VisionOCRResult
in the generated protocol. Report bounds in full screenshot pixels.

The offline Python packager takes an adapter, a relocatable runtime and
locked dependency files. It emits a host ZIP and a small catalog manifest.
An isolated package declares a host, self-check command and optional file
digests. The self-check reads an empty object and returns `{"ok":true}`
before activation. Catalog archives use an exact SHA-256 and an optional
HTTPS URL. Prestage offline ZIPs under `plugins/.artifacts/<sha256>.zip`
in the Engine state directory. The same content is reusable across workspaces.

### Model identity and distribution

Use `--models <dir>` to include weights and configuration in the ZIP, or
add `--split-models` to emit a model ZIP reusable across host builds.
`--model-url <https-url>` enables separate distribution. For offline
installation, stage the model archive at the same content-addressed cache
location as host archives using its ZIP SHA-256. The Engine expands it into
the pending version's `models/` directory before self-check. A new model
requires a new plugin version. Installed versions retain their own files.

For `modelDigest`, sort the full `models/...` paths in UTF-8 byte order.
For each path, append the path and its lowercase hex SHA-256 as UTF-8
strings, each prefixed by its byte count as an unsigned big-endian 64-bit
integer. Hash the resulting stream with SHA-256. Both packaging modes use
the same identity. Extra files, absent weights, mismatched contents or
changes to the staged package during self-check abort installation.

### Runtime layers and single-file installation

`--split-runtime` puts the interpreter in a host-specific archive. Use
`--runtime-module paddle` to place that dependency under `runtime/site`.
The runner imports dependencies only from its package and interpreter.
The install resolves `runtimeArchive` and `modelArchive` by digest before
running the self-check. Set `--runtime-url` and `--model-url` to distribute
these independently over HTTPS.

`--offline-bundle` also generates one directly installable ZIP for users who
cannot access the release host. Verified embedded resources enter the same
cache as catalog resources. Each ZIP has a 512 MiB expanded size limit.
The installed package digest is independent of the delivery method.
