# Bilibili CLI extension

This optional package runs as a separate process through Vilox's existing CLI
plugin manager. Studio invokes its declared `flow decode` contribution through
the generic network API with materialized evidence. The same stdin/stdout
protocol is available for a future authorized Worker caller; attempt-scoped
Worker invocation is separate integration work. The package does not register
Bilibili handlers in the public Engine, install a Skill, contact internal
services, open devices, or modify traffic.
The extension version is 1.1.2; this does not change the core Vilox version.

Build from the repository root into a new archive outside this source tree:

```sh
python3 extensions/bilibili/build.py --output /tmp/bilibili-cli.vilox-plugin
vilox plugin install --source /tmp/bilibili-cli.vilox-plugin
vilox help bilibili
printf '%s' '{"code":-509}' | vilox bilibili mock error
```

The archive contains the current platform's binary. Cross builds use the normal
Go `GOOS`/`GOARCH` environment. Binary output is temporary build material and is
not checked in. `build.py` reuses `packaging/extension.py`; the source directory
itself is not an installable binary package.

Every operation reads exactly one JSON object from stdin and returns JSON.
`bodyBase64` and `descriptorBase64` are standard base64 strings. Built-in schemas
cover infoc, the nine supported binary metadata headers, and BroadcastFrame.
They are wire snapshots from the supplied local bapis reference; language
generator options were omitted. No CA, credentials, or endpoint configuration
is included. A user-supplied `--descriptor /path/file.desc` imports a complete
FileDescriptorSet with dependencies and takes precedence over built-in files
with the same path. The import affects only that process.

Examples of input objects:

| Command | Input |
| --- | --- |
| `flow decode` | See `examples/flow-request.json` and its actual `flow-response.json`. |
| `environment plan` | `{"environment":"uat","hostsText":"192.0.2.1 app.example\n","overrides":{"app.example":"192.0.2.2"},"color":"blue"}` |
| `schema compile` | `{"sources":{"sample.proto":"syntax=\"proto3\"; package demo; message Item {string name=1;}"},"roots":["sample.proto"]}` |
| `method resolve` | `{"path":"/sub?platform=web","direction":"request"}` |
| `grpc encode` | `{"messageType":"bilibili.metadata.fawkes.FawkesReq","message":{"env":"uat"},"framed":true,"encoding":"gzip"}` |
| `grpc decode` | `{"messageType":"bilibili.metadata.fawkes.FawkesReq","bodyBase64":"EgN1YXQ=","framed":false}` |
| `headers decode` | `{"headers":{"x-bili-fawkes-req-bin":["EgN1YXQ="]},"trailers":{}}` |
| `mock error` | `{"code":-509}` |
| `neuron decode` | `{"bodyBase64":"..."}` |
| `neuron query` | `{"bodyBase64":"...","query":{"eventId":"sample.click","extendedFields":{"epid":"96852"}}}` |
| `moss decode` | `{"bodyBase64":"..."}` |
| `moss rewrite` | `{"bodyBase64":"...","replacement":{"target_paths":["/demo.Service/Watch"]}}` |

`grpc decode` and `grpc encode` require explicit `framed: true` for the 5-byte
length-prefixed transport or `false` for bare protobuf. Invalid frames never
fall back to a raw message. Framed operations reuse the generic Engine codec
for identity, gzip and zlib-wrapped deflate; zstd returns `UNSUPPORTED_ENCODING`
when no codec is installed. Decoder output contains `messages` with each
message's compression flag and decoded JSON. Encoding accepts either one
`message` or `messages: [{"compressed":true,"message":{...}}]`. A bare payload
must contain exactly one uncompressed message. Use `path` and `direction`
(`request` or `response`) instead of `messageType` to resolve a method. The
viewunite mock alias and web broadcast subscription alias remain supported.

`headers decode` accepts repeated values, comma-joined binary values, padded or
unpadded base64, case-insensitive names, and HTTP/1 terminal metadata folded
into initial headers. It errors on malformed known headers. Header values may
contain sensitive data; treat the output like the original capture.

`mock error` returns the existing `NetworkMockResponse` contract: HTTP 200,
gRPC trailers-only, `bili-status-code`, and rich status. The mappings are
`-509 -> 8`, `-503 -> 14`, otherwise `2`. The outer rich status agrees with
`grpc-status`; an Any `bilibili.rpc.Status` detail retains the business code.
The command does not apply a Mock rule. Supply this response to the existing
generic Mock API under a test's authorized scope.

Neuron commands expect a complete, HTTP-content-decoded RecordIO upload.
Queries match the top-level `event_id` or individual batched exposure IDs with
an exact string-map subset. `complete: false` preserves framing/protobuf
failures even when matching events were found. This is offline querying of a
supplied capture; it does not imply a live Worker assertion was registered.

Moss commands operate on one complete, already unframed BroadcastFrame. Known
Any payloads decode to JSON; unknown payloads retain their raw base64 bytes.
In flow details, those opaque bodies produce `partial` with `DESCRIPTOR_REQUIRED`.
Rewriting a known body preserves frame options, target path, type URL prefix,
and unknown frame fields. HTTP/2 DATA reassembly and live long-connection chunk
assembly are transport work; a body chunk is not implicitly a complete frame.

`flow decode` is the shared business boundary for workbench and Worker callers.
Its stable JSON Schema is `flow.schema.json` (`$defs/input` and `$defs/output`);
`flow.ts` supplies the matching TypeScript envelope. Input is:

```json
{
  "flow": { "flowId": "...", "url": "...", "...": "the complete core Flow object" },
  "payloads": { "evidence-id-from-this-flow": "standard-base64" },
  "descriptorBase64": "optional-complete-FileDescriptorSet",
  "requestMessageType": "optional.explicit.Request",
  "responseMessageType": "optional.explicit.Response",
  "neuronQuery": { "eventId": "optional.event", "extendedFields": { "epid": "96852" } }
}
```

The result always retains the input `flowId`, `schemaVersion: 1`, a status
(`decoded`, `partial`, `unsupported`, `error`), and `sections`. Each section
declares `id`, `kind`, `title`, `status`, and optional `evidenceIds`, JSON-object
`data`, and `{code,message}` error. Known kinds are `metadata`, `grpc`, `neuron`,
`moss`, and `advertising`. Render `data` as data, never as executable HTML/code.
The caller chooses the installed plugin; the workbench must not choose a
business plugin by guessing from a hostname.

The manifest declares `decoders: [{"id":"flow-details","command":"flow decode",
"schemaPath":"flow.schema.json"}]`. Engine's `network.decoders` catalog exposes
this contribution. `network.decodeFlow` accepts only `flowId`, `pluginId`,
`pluginVersion`, and `decoderId`; it loads the authorized workspace's original
Flow and complete body evidence, invokes the installed enabled contribution,
and validates both its declared schema and the generic output contract. The
result wraps the output with plugin identity and a saved provenance `evidenceId`.
This local process runs with the host user's OS permissions; the invocation
protocol limits its supplied input and displayed output, not its filesystem
permissions. Caller cancellation retires its owned process group; no fixed
business deadline is added. RPC byte-budget failures and process/schema errors
remain execution errors (`PLUGIN_DECODER_*`); truncated stderr is reported as
`PLUGIN_DECODER_STDERR_TRUNCATED` without exposing its raw contents. Caller
cancellation and an explicitly supplied deadline report `PLUGIN_DECODER_CANCELLED`
and `PLUGIN_DECODER_DEADLINE_EXCEEDED` after process retirement.

The caller authorizes the workspace/flow and materializes complete evidence.
The plugin rejects payload keys outside this flow's body refs, checks available
raw-body hash/size, and selects explicit HTTP-decoded refs for compressed HTTP
bodies. It does not read the evidence store or fetch omitted payloads. Open,
incomplete or truncated flow bodies remain `partial`; metadata can still be
shown. gRPC transport is selected from `Flow.Grpc`/content type, with no bad-frame
fallback. A supplied message type on a non-gRPC flow decodes bare protobuf.
Neuron is recognized by its dataflow host or the reference `neuron-events`
header plus octet-stream content type. Advertising endpoints are limited to
the reference billing wise, conversion mobile v1/v2, and btp show/click/jump
URLs. All `uploads` and repeated monitor query values are retained.

Execution errors use stderr and exit 65 for malformed input, invalid descriptor,
foreign evidence (`BILIBILI_PAYLOAD_NOT_FROM_FLOW`), or unsupported remote access.
Output-write failure uses 74 and command syntax uses 64. Protocol failures stay
inside the JSON section: `INVALID_PAYLOAD`, `UNSUPPORTED_ENCODING`,
`DESCRIPTOR_REQUIRED`, `PAYLOAD_REQUIRED`, `HTTP_DECODED_PAYLOAD_REQUIRED`,
`PAYLOAD_IDENTITY_MISMATCH`, `INCOMPLETE_FLOW`, or `NEURON_BATCH_PARTIAL`. A
partial/error result, process timeout, disabled plugin, or invalid output must
leave the caller's original flow view available.

`environment plan` parses explicitly supplied hosts text or a cached snapshot,
then applies local overrides and emits `hosts` and `requestHeaders` with
`x1-bilispy-color`. It does not apply the plan. The returned `cache` snapshot
records environment, original text and SHA-256; replay rejects a different
environment or edited cache. Input sources are exclusive, with no silent remote
fallback. Supported environment labels are fat1/uat/pre/prod. A non-production
plan requires actual host mappings. This preserves the verified Hassan text /
cache / local-override model without inventing endpoint prefixes.

The supplied Hassan client establishes remote UAT/PRE hosts paths only, and BSR
requires its management/download protocol plus credentials. No remote request
is made here; `hassan fetch` and `bsr fetch` fail with `UNSUPPORTED_REMOTE_ACCESS`.
An exported hosts file or imported complete descriptor remains usable offline.

Source checks used only the supplied repositories, without running their tools:

| Behavior | Local reference |
| --- | --- |
| `-509 -> 8`, `-503 -> 14`, default `2` | `mitmproxy-addons/addons/datamock/datamock.py`, `GRPC_ECODE_STATUS` and `make_grpc_response` |
| Binary metadata and BroadcastFrame descriptors | `mitmproxy-addons/addons/grpcviewer/{grpcheader,grpcviewer}.py` and its bapis schemas |
| Neuron RecordIO and header recognition | `mitmproxy-addons/addons/grpcviewer/neuronviewer.py`, `parse_record` and `is_neuron_flow` |
| Billing / conversion / monitor endpoint scope | supplied `gradation_air/tests/ad/rules_store.py` |
| Hosts text, local overrides, cache, coloring | `mitmproxy-addons/addons/butils/butils.py` |
| Remote UAT/PRE support only | `mitmproxy-addons/client/hassan.py`, `fetch_working_env_hosts` |
| BSR management and descriptor download prerequisites | `mitmproxy-addons/client/{management,repository}.py` |

The rich gRPC outer status intentionally follows the selected transport status;
the older mock's outer status `2` is not reproduced for mappings `8` and `14`.
The original business value remains in the inner Any and `bili-status-code`.

Remaining scope: authenticated BSR/Hassan fetching, local bapis/protoc command
orchestration, Hassan rule import, applying environment plans, cross-flow ad
correlation, App SDK tools, incremental stream reassembly, and attempt-scoped
Worker invocation. The generic Engine boundary owns host authorization and
plugin invocation; Studio displays declared structured output with its source.

Run package checks without shared state:

```sh
cd engine
go test ./internal/netplane/bilibili/...
cd ..
python3 -m unittest discover -s extensions/bilibili/tests
```

The package test builds temporary binaries, installs into a temporary state
directory, executes the real `vilox bilibili` route, and checks disable/remove.
