# Bilibili extension

This optional CLI plugin owns Bilibili protocol decoding, source lookup,
environment planning, Mock migration and GoblinX tool calls. Engine calls only
the sources, decoders and actions declared in `plugin.json`; it does not
import Bilibili protocol code. The package is independent of Skills and test
fixtures. A local process is not an OS sandbox.

## Install and call

Build and install the package with the normal plugin manager:

```sh
python3 extensions/bilibili/build.py --output /tmp/bilibili.vilox-plugin
vilox plugin install --source /tmp/bilibili.vilox-plugin
vilox plugin list
vilox plugin settings get --json '{"pluginId":"vilox-bilibili"}'
```

The archive contains the current platform binary, `plugin.json`,
`package.json`, `business.ts`, `flow.ts`, the decoder output and context
schemas, examples and this README. The protocol `.proto` sources are embedded in
the binary at build time, not shipped as a separate archive directory. Go
cross-builds use the existing module. No CA, private credential, internal
endpoint default or generated binary is committed.

The manifest declares machine-readable `actions`: the
machine-readable capability surface behind `vilox bilibili <action>`, the
`vilox_plugin` `invoke` MCP tool and the home agent loop. `vilox bilibili
<action> --json '{...}'` projects a declared action onto the host CLI, for
example `vilox bilibili tapd-read --json '{"type":"story","project":"...","id":"..."}'`.
Actions whose CLI projection is not declared (such as `bsr.fetch`) remain
callable through `plugin.invoke` and cases; streaming commands are Engine-internal.

`vilox plugin invoke` accepts only actions declared in the manifest. The plugin's
other commands are selected by Engine through the corresponding manifest
declarations: source/context commands for source lookup, `flow decode` for the
installed decoder, `flow stream` for the declared streaming decoder, and the
environment/migration commands for their own Engine methods. They are not a
separate root CLI namespace.

### Common actions

Frequently called subset of the manifest actions. Settings are declared by the
manifest and read or written through `plugin.settings.get` and
`plugin.settings.set`; every declared action is callable through
`plugin.invoke`. The complete list with input schemas is the `actions` array in
`plugin.json`.

| Action | Input | Behavior |
| --- | --- | --- |
| `fawkes.download` | `{app?,build,out}` | Read one Fawkes build and download its unique artifact |
| `tapd.read` | `{type:"bug"\|"story"\|"tcase",project,id}` | Read the TAPD item text |
| `environment.plan` | `{environment,hostsText?,overrides?,color?}` | Build a `networkEnvironment`; does not apply it |
| `goblin.invoke` | `{device:{deviceId,platform,kind,debugTarget,appId},tool,args}` | Call one tool in the App's GoblinX SDK |

Example environment plan through the generic plugin API:

```sh
vilox plugin invoke --json '{
  "pluginId":"vilox-bilibili",
  "action":"environment.plan",
  "input":{
    "environment":"uat",
    "hostsText":"192.0.2.10 dataflow.biliapi.com"
  }
}'
```

## Plugin commands

Most commands read one JSON object from stdin and write one JSON object. Binary
fields use standard base64. `flow stream` uses an independent JSONL protocol;
`moss stream` consumes explicitly framed binary stdin and emits one result per
message.

| Command | Input / behavior |
| --- | --- |
| `resolve-app` | `{platform?,source?,build?,commit?,workspace?}`; Fawkes build or explicit commit → `{commits:{kntr,bapis},fallback}` |
| `descriptor` | `--commit <sha\|master>`; compile or reuse `~/.vilox/bilibili/descriptors/<commit>.desc` → `{file}` |
| `search` | `{query,kinds?,paths?,commit?,protocolCommit?}` over kntr code, `.knowledge`, bapis proto and 知了; returns `{results,skipped}` |
| `read` | `{ref}` where ref is `kntr@commit:path`, `bapis@commit:path` or `zhiliao:id` |
| `publish` | `{title,body,source,ref,tags}`; create a 知了 document with source metadata |
| `tapd read` | `{type:"bug"\|"story"\|"tcase",project,id}` |
| `fawkes download` | `{app?,build,out}` |
| `goblin` | Call the App's GoblinX SDK once and return `{result}` |
| `flow stream` | Streaming decoder; JSONL init/chunk/end protocol with captured flow chunks |
| `flow decode` | Decode one complete flow payload into declared detail sections |
| `bsr references` | `{baseUrl,authorizationEnv?,module}` |
| `bsr fetch` | `{baseUrl,authorizationEnv?,owners:["owner"],reference:"branch-or-ref"}` |
| `schema compile` | `{sources:{"sample.proto":"..."},roots:["sample.proto"]}` |
| `method resolve` | `{path:"/sub?platform=web",direction:"request"}` |
| `grpc decode/encode` | Explicit `framed:true/false`, `messageType` or `path`+`direction`; `bodyBase64` or `message`/`messages` |
| `headers decode` | `{headers:{"x-bili-fawkes-req-bin":["EgN1YXQ="]},trailers:{}}` |
| `mock error` | `{code:-509}`; return a generic NetworkMockResponse, does not apply it |
| `neuron decode/query` | `{bodyBase64,query?:{eventId,extendedFields?}}` |
| `moss decode/rewrite` | `{bodyBase64,replacement?:{...}}`, complete unframed BroadcastFrame |
| `environment plan` | `{environment,hostsText?,overrides?,color?}` |
| `environment resolve` | `{environment,color?,overrides?,hostsPath?}`; fetch hosts and write `~/.vilox/bilibili/hosts/<env>.json`, return `{networkEnvironment}` |
| `hassan fetch` | `{baseUrl,authorizationEnv?,environment,hostsPath?,overrides?,color?}` |
| `hassan rules` | `{baseUrl,authorizationEnv?,environment}`; read-only pagination |
| `hassan import` | `{baseUrl?,authorizationEnv?,environment}`; paginated read plus `{library,skipped}` |
| `legacy import` | `{directory:"/absolute/old/mitmproxy"}`; read `<host>/<path>` bodies into `{library,skipped}` |
| `ad correlate` | `{body,correlationId?,targets:[{adCB:"/data/ad_info/ad_cb",requestId:"/data/ad_info/request_id",prefix:"business_card-"}]}` |
| `ad query` | `{report:{reportKind,reports:[...]},query:{correlationId,event?,expected?:{...}}}` |
| `wise audit` | `{captured,case,adCb,sourceId,events,expectations,captureWindows?}`; byte-exact audit of one sealed recording window, exit 65 when unsatisfied |
| `export curl/grpcurl` | `{flow,bodyBase64,descriptorBase64?}`; command plus named base64 attachments, never executes |
| `image preview` | `{bodyBase64}`; standalone browser AVIF preview attachment |

## Sources and credentials

The manifest declares three source families:

- `bapis`: protocol definitions from the Bilibili bapis repository;
- `kntr`: tested-App code and `.knowledge` routing;
- `zhiliao`: 知了 knowledge documents.

Code repositories are bare repositories under `~/.vilox/bilibili`. All Git
subprocesses set `GIT_NO_LAZY_FETCH=1`.

Fawkes and 知了 credentials are read from
`~/.vilox/bilibili/config.json` (`fawkesToken`, `fawkesUser`, `zhiliaoKey`),
not shell environment variables. The manifest declares these settings and the
file path; Engine merges supplied values into the file atomically with mode
0600 and reports only whether secret values are set. Studio renders the
declared settings under the plugin card without knowing which plugin owns them.

## Descriptor and remote provenance

BSR uses the reference `Management/DumpDescriptions` and `ListReferences`
application/proto POST protocol. The downloaded protobuf is
`DumpDescriptionsFile`, not `FileDescriptorSet`. Returned bundles contain the
validated descriptor, requested reference/owners, module commits, failed
modules, SHA-256 and completeness. A failed module prevents `complete:true`; a
different reference or unresolved import fails. The signed download URL and
credential never enter provenance.

`authorizationEnv` names an existing secure environment variable whose value
supplies the Authorization header. No secret value is accepted in a manifest or
command argument. Authentication is not forwarded to another origin, including
redirects. TLS verification stays enabled. There are no retries or silent
offline fallbacks; caller cancellation/deadline governs remote reads.

`descriptor` resolves a Git reference to its commit, reads every `.proto` under
`bilibili/` plus the `third_party/` import graph, and writes the compiled
descriptor to `~/.vilox/bilibili/descriptors/<commit>.desc`. If that commit
file already exists, it is returned directly as `{file}`. The command reuses
Vilox's protoc-compatible compiler rather than adding a compiler binary. It
never checks out or modifies the source repository. The resulting file is
supplied with the global `--descriptor /path/file.desc` option; an imported
descriptor overrides built-in files with the same path.

Code search without `paths` defaults to `srcs/`; `skipped` counts unique
repository files that could not be read. Hassan's verified default hosts paths
are UAT id 6 and PRE id 7. FAT1, production and customized deployments require
an explicit `hostsPath`; no URL prefix is guessed.

## Protocols and report assertions

Framed gRPC uses the shared codec for identity, gzip, zlib deflate and zstd,
including mixed compressed/uncompressed messages. Bare protobuf requires
`framed:false`, exactly one uncompressed message and no transport encoding.
Malformed framing never falls back to bare protobuf. Unary grpcurl export
requires one message and resolves it using the exact complete descriptor
attached to the export.

Built-in protocol descriptors embedded in the binary cover locale, metadata,
fawkes, restriction, exps, device, network and gRPC status details.
Repeated/comma-joined values, padded/unpadded base64 and HTTP/1 folded trailers
are supported.

`mock error` maps -509→8, -503→14, otherwise→2. The outer rich status agrees
with `grpc-status`; the inner `bilibili.rpc.Status` and `bili-status-code`
retain the business code.

Neuron validates RecordIO CRC8 and decodes `infoc.AppEvent`, preserving
top-level and batched exposure events. Query matches exact event ID and
string-map subsets. Framing/protobuf failures keep `complete:false`, even if a
match was found.

Advertising decode retains every upload and repeated monitor query parameter.
Correlation modifies only explicit existing JSON pointers; missing targets fail
atomically and untouched 64-bit JSON integers remain exact.

`wise audit` restores the original Popular byte-level field oracle. It reads one
sealed closed recording window (the `net.request(...).wait({recordingId})`
result plus its `window`), decodes every upload with lossless number handling
(`json.Decoder.UseNumber`, so unsafe 64-bit identifiers never collapse through a
float64 the way the JS decoder does), and compares each declared scalar field by
exact string. The original case-family filter (`ad_cb`, `src_id`, event set) is
validated against the supplied metadata. It never fetches traffic or resolves
the acceptance plan; the recording boundary stays a separate caller review. The
document is written first, then the command exits 65 when the exact-count or
field-subset assertions are not satisfied in that window, mirroring the original
`oracle.py` contract.

## Author helper

`business.ts` is a packaged TypeScript helper over the generic `net` capability.
For an already captured complete flow:

```ts
import { createBilibili } from './extensions/bilibili/business'
const bilibili = createBilibili(net)
const captured = await net.capture({ host: 'dataflow.biliapi.com' })
await bilibili.flow(captured.flow.flowId).neuron.event('sample.click')
  .toHaveBeenReported({ extendedFields: { epid: '96852' }, times: 1 })
```

The result retains the inspected flow ID. Partial batches and mismatched flow
IDs fail rather than inventing a complete count. For unsafe advertising
integers use the lossless `ad query` command.

For a recording that has already been stopped:

```ts
const recording = await net.record({match: {host: 'cm.bilibili.com'}})
// Perform the actual UI action and observe its end condition.
await recording.stop()
await bilibili.ad.billing({correlationId, event: 'show'})
  .toHaveBeenReported({recordingId: recording.recordingId, times: 1})
```

The helper does not open a recording itself. It reads every matching request in
the stopped recording's fixed window, decodes each flow once and counts all
business events, including multiple events in one HTTP upload. Missing or
incomplete windows fail an exact-count assertion. A live assertion waits on the
generic observation cursor; its positive result retains completeness separately
from the match.

`wiseFeedExpected` maps the legacy feed `client_ip`/`card_index` model.
`wisePopularExpected` handles Popular's camelCase `adInfo`, retaining source
JSON types and leaving `av_id` absent unless explicitly supplied.

## Decoder context

The decoder manifest declares `contextSchema: "context.schema.json"`. Engine may
materialize an explicit workspace JSON asset into `context` under the installed
version's schema. No implicit latest/global descriptor is read. The context is a
complete `DescriptorBundle` returned by the descriptor commands. The business
validator checks the descriptor SHA-256, reference/source and complete import
graph; failed modules or source conflicts reject the decode. Output metadata
records the declared descriptor provenance.

## Workbench decoder boundary

The manifest declares `flow-details` → `flow decode`. Engine selects the installed
decoder explicitly, materializes the complete captured body evidence and
validates the declared output. Foreign references fail; malformed, partial or
unsupported sections remain structured while the original flow remains
available.

Output is schema version 1 with the same `flowId`, status and sections. Each
section has id, kind, title, status, evidence IDs, JSON-object data and an
optional `{code,message}` error. Known kinds are `metadata`, `grpc`, `neuron`,
`moss` and `advertising`. A missing schema is a genuine
`DESCRIPTOR_REQUIRED`, never a guessed message.

## Goblin action

Manifest action `goblin.invoke` runs `vilox-bilibili goblin` for one call. The
case runtime injects the current device route and the caller supplies the tool:

```json
{"device":{"deviceId":"...","platform":"android|ios|harmony","kind":"...","debugTarget":"...","appId":"..."},"input":{"tool":"group.name","args":{}}}
```

The action derives a loopback route from the device facts: the iOS simulator
uses `127.0.0.1:19820` directly; Android allocates
`adb -s <target> forward tcp:0 tcp:19820`; Harmony allocates
`hdc -t <target> fport tcp:<local> tcp:19820`; an iOS physical device starts
`iproxy` for the selected UDID. The forward or proxy is removed when the call
finishes. No LAN listener is opened.

The bridge speaks kntr's JSON-RPC 2.0 string IDs with four-byte big-endian
length frames (10 MiB maximum), performs `discover`, then `invoke` with
`{tool,args}`, and returns the tool's raw JSON result as `{result}`. JSON-RPC
errors fail the command and preserve their message. There is no session,
durable request state or replay.

## Streaming decoder

`decoders[].streamCommand` selects `flow stream`. Engine's
`extensions.Manager.OpenDecoderStream(ctx, pluginID, version, decoderID, flow,
configuration, started)` starts the installed package's real entrypoint and
returns a `DecoderStream` with the validated init response.

`Chunk` and `End` exchange one JSONL request/response at a time. Chunk sequence,
per-direction byte offsets, body budget and duplicate evidence IDs are checked
by `DecoderStreamCursor`. `Close` cancels and reaps the process group. If a
request was written before the reply failed, the error identifies the reply as
unknown; a caller must not blindly send that request again.

The decoder protocol is independent of the Goblin action:

```json
{"type":"init","flowId":"fixture-flow","flow":{"flowId":"fixture-flow","url":"https://fixture.invalid/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel"}}
{"type":"chunk","flowId":"fixture-flow","chunk":{"flowId":"fixture-flow","sequence":"1","kind":"body","direction":"response","offset":"0","evidenceId":"captured-evidence","bodyBase64":"AAAAAAA="}}
{"type":"end","flowId":"fixture-flow","complete":true}
```

An optional `context` belongs only to init. Output has
`{type,flowId,sequence,pending,terminal,complete,sourceEvidenceIds,output}`.
A completed message spanning chunks cites every contributing captured evidence
item; a partial raw header or payload produces no message section. End with a
pending fragment or `complete:false` is terminal partial, never a complete
decode.

Moss gRPC framing uses the shared incremental reader
(identity/gzip/deflate/zstd). WebSocket data is reassembled from captured
FIN/opcode facts; controls remain separate sections. Unknown extensions or
compression, orphan continuations and malformed fragments produce explicit
partial diagnostics. This CLI path does not prove live Studio stream rendering.

## Verification and limits

```sh
go -C engine test -race ./internal/extensions
python3 -m unittest discover -s extensions/bilibili/tests
node --experimental-strip-types --test extensions/bilibili/tests/business.test.mjs
```

Tests use real loopback HTTP/TCP counterparts, protocol disconnects, an actual
built/installed extension subprocess, package enable/disable/remove, CRC damage,
malformed output and process cancellation. This is local protocol and
installation evidence, not authenticated internal-service or actual App/device
acceptance. No remote business system is modified by these tests.

Sources read without running their tools: supplied mitmproxy-addons management,
Hassan/hosts, grpcviewer and datamock implementations/bapis; gradation_air ad
helper/rules_store; kntr debug/goblinx protocol/server/tool schemas and BUVID
assembly; goblin-x device/bridge registration. Secrets and CA material are
excluded.
