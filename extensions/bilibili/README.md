# Bilibili extension 1.2.0

This independently removable CLI package owns Bilibili protocol, sources,
environment, report assertions and kntr App SDK interoperability. Engine invokes
only declared contributions; the package is separate from Skills and testing
assets. A local process is not an OS sandbox.

The manifest declares `sources` (`bapis` protocol, `kntr` code, `zhiliao`
knowledge), `resolveApp`, `descriptor` and `context` commands. Code sources are
bare repositories under `~/.vilox/bilibili`; `kntr.git` shares the developer
checkout's objects through `objects/info/alternates` instead of cloning it.

| Command | Input / behavior |
| --- | --- |
| `resolve-app` | `{platform?,source?,build?,commit?,workspace?}`; Fawkes build or explicit commit → `{commits:{kntr,bapis},fallback}` |
| `descriptor` | `--commit <sha|master> --out <file>`; compile the pinned bapis closure |
| `search` | `{query,kinds?}` over kntr code, `.knowledge`, bapis proto and 知了 |
| `read` | `{ref}` where ref is `kntr@commit:path`, `bapis@commit:path` or `zhiliao:id` |
| `publish` | `{title,body,source,ref,tags}`; create a 知了 document with source metadata |
| `tapd read` | `{type:"bug"|"story"|"tcase",project,id}` |
| `fawkes download` | `{app?,build,out}`; download the unique build artifact |

```sh
python3 extensions/bilibili/build.py --output /tmp/bilibili.vilox-plugin
vilox plugin install --source /tmp/bilibili.vilox-plugin
vilox help bilibili
printf '%s' '{"code":-509}' | vilox bilibili mock error
```

The archive contains the current platform binary. GOOS/GOARCH cross builds use
the existing Go module. No CA, private credentials, internal endpoint defaults
or generated binaries are committed. Installation/disable/remove use the normal
CLI plugin manager. CLI state, fixtures and builds in tests are temporary.

Most commands read one JSON object and return one JSON result. Binary fields
are standard base64. Exceptions: `sdk serve` and `flow stream` use independent long-lived JSONL protocols; `moss stream`
uses explicit framed binary input and emits one JSON result per message.

| Command | Input / behavior |
| --- | --- |
| `flow stream` | Declared streaming decoder; fixed flow/context init, authorized chunk evidence, explicit complete/partial end |
| `flow decode` | `examples/flow-request.json`; declared details envelope in `flow.schema.json` and `flow.ts` |
| `bsr references` | `{baseUrl,authorizationEnv?,module}` |
| `bsr fetch` | `{baseUrl,authorizationEnv?,owners:["owner"],reference:"branch-or-ref"}` |
| `descriptor` | `--commit` + `--out`; see above |
| `schema compile` | `{sources:{"sample.proto":"syntax=\"proto3\"; package demo; message Item {string name=1;}"},roots:["sample.proto"]}` |
| `method resolve` | `{path:"/sub?platform=web",direction:"request"}` |
| `grpc decode/encode` | Explicit `framed:true/false`, `messageType` or `path`+`direction`; `bodyBase64` or `message`/`messages` |
| `headers decode` | `{headers:{"x-bili-fawkes-req-bin":["EgN1YXQ="]},trailers:{}}` |
| `mock error` | `{code:-509}`; returns a generic NetworkMockResponse, does not apply it |
| `neuron decode/query` | `{bodyBase64,query?:{eventId,extendedFields?}}` |
| `moss decode/rewrite` | `{bodyBase64,replacement?:{...}}`, complete unframed BroadcastFrame |
| `environment plan` | `{environment,hostsText? or cached?,overrides?,color?}` |
| `environment resolve` | `{environment,color?,overrides?,hostsPath?}`; fetches or reads cached hosts, writes `~/.vilox/bilibili/hosts/<env>.json`, returns `{networkEnvironment}` |
| `hassan fetch` | `{baseUrl,authorizationEnv?,environment,hostsPath?,overrides?,color?}` |
| `hassan rules` | `{baseUrl,authorizationEnv?,environment}`; read-only pagination |
| `hassan import` | `{baseUrl?,authorizationEnv?,environment}`; paginated read plus `{library,skipped}`; same-path records share a rule |
| `legacy import` | `{directory:"/absolute/old/mitmproxy"}`; reads `<host>/<path>` bodies into `{library,skipped}` |
| `ad correlate` | `{body,correlationId?,targets:[{adCB:"/data/ad_info/ad_cb",requestId:"/data/ad_info/request_id",prefix:"business_card-"}]}` |
| `ad query` | `{report:{reportKind,reports:[...]},query:{correlationId,event?,expected?:{...}}}` |
| `export curl/grpcurl` | `{flow,bodyBase64,descriptorBase64?}`; command plus named base64 attachments, never executes |
| `image preview` | `{bodyBase64}`; standalone browser AVIF preview attachment |

## Descriptor and remote provenance

BSR uses the reference `Management/DumpDescriptions` and `ListReferences`
application/proto POST protocol. The downloaded protobuf is DumpDescriptionsFile,
not FileDescriptorSet. Returned bundles contain the complete validated descriptor,
requested reference/owners, module commits, failed modules, SHA-256 and completeness.
A failed module prevents `complete:true`; a different reference or unresolved
imports fails. The signed download URL and credential never enter provenance.

`authorizationEnv` is the name of an existing secure environment variable whose
value supplies the Authorization header. No secret value is accepted in a
manifest or command argument. Authentication is not forwarded to another origin,
including redirects. TLS verification stays enabled. There are no retries or
silent offline fallbacks; caller cancellation/deadline governs remote reads.

`descriptor` resolves a Git reference to its commit, reads every `.proto` under
`bilibili/` plus the `third_party/` import closure, and writes the frozen
descriptor to `--out`. It reuses Vilox's existing protoc-compatible compiler
rather than adding a compiler binary/dependency. It never checks out or modifies
the source repository. The resulting file is supplied using the global
`--descriptor /path/file.desc` option. An imported descriptor overrides built-in
files with the same path. Live workbench descriptor configuration is a separate
Engine integration; no global descriptor is silently selected.

Hassan's verified default hosts paths are UAT id 6 and PRE id 7. FAT1, production
and customized deployments require an explicit `hostsPath`; no URL prefix is
guessed. All four labels work with supplied hosts/cache and local overrides.
`environment resolve` fetches UAT/PRE, reuses a cached snapshot for FAT1 when
present, and lets PROD or FAT1 proceed from explicit overrides.
`environment plan` emits the typed `networkEnvironment` object
(`hostsOverrides` and `requestHeaderOverrides` arrays) for workspace or test
network configuration, alongside the parsed hosts/color diagnostics; it does
not apply them. An explicit empty production profile clears inherited overrides. Its cache binds the
original text, environment and SHA-256; edited or wrong-environment caches fail.

Hassan rules are fetched through read-only query POSTs. Both import commands
emit `{library, skipped}`: rules under `rules/`, scenes in the library, and no
workspace writes. Hassan records sharing
method, host and path become one rule with one response per record; Hassan scene
names become Mock scenes. Request-header (`scene_type:2`) and path-regex records
are reported in `skipped` instead of being turned into invented rules. gRPC JSON
bodies require a descriptor resolving that method and become framed bytes with
explicit successful terminal metadata. The old directory importer preserves
source paths, rejects links/non-body layouts and never deletes or activates a
scene.

## Protocols and report proof

Framed gRPC uses the shared codec for identity, gzip, zlib deflate and zstd,
including mixed compressed/uncompressed messages. Bare protobuf requires
`framed:false`, exactly one uncompressed message, and no transport encoding.
Malformed framing never falls back to bare protobuf. Unary grpcurl export
requires one message and resolves it using the exact complete descriptor attached
to the export. Exports preserve binary request
attachments and shell-quote every captured argument; save the returned files
under their declared names before running the command. Exports may contain the
original request's sensitive headers and have the same access scope as evidence.

Nine built-in binary metadata schemas cover locale, metadata, fawkes, restriction,
exps, device, network and status. Repeated/comma-joined values, padded/unpadded
base64 and HTTP/1 folded trailers are supported. The two source path aliases
(viewunite mock and broadcast subscription) remain intact.

`mock error` maps -509→8, -503→14, otherwise→2. The outer rich status agrees with
grpc-status; inner Any bilibili.rpc.Status and bili-status-code retain the business
code. It deliberately corrects the old tool's inconsistent outer status.

Neuron validates RecordIO CRC8 and decodes infoc.AppEvent, preserving top-level
and batched exposure events. Query matches exact event ID/string-map subsets.
Framing/protobuf failures keep `complete:false`, even if a match was found.
Advertising decode retains every upload and repeated monitor query parameter.
Correlation modifies only explicit existing JSON pointers; missing targets fail
atomically and untouched 64-bit JSON integers remain exact. Query compares exact
JSON types and values, without legacy implicit string conversion.

`business.ts` is a standalone TypeScript author helper over the generic
`net.decode` capability. For already captured complete flow evidence:

```ts
import { createBilibili } from './extensions/bilibili/business'
const bilibili = createBilibili(net)
const captured = await net.capture({ host: 'dataflow.biliapi.com' })
await bilibili.flow(captured.flow.flowId).neuron.event('sample.click')
  .toHaveBeenReported({ extendedFields: { epid: '96852' }, times: 1 })
```

The proof retains flowId. Partial batches, mismatched flow
IDs and unsafe JSON integer values fail rather than inventing a complete count.
For unsafe advertising integers use the lossless `ad query` CLI. The flow assertions inspect explicit captured evidence. Live event assertions
use the generic producer-event cursor API:

```ts
await bilibili.neuron.event('sample.click').toHaveBeenReported({
  afterSeq: 0, extendedFields: { epid: '96852' }, timeoutMs: 10000,
})
```

Each consumer owns its cursor and flow-ID deduplication. Pending/resolved flow
IDs track ordinary uploads without permanently poisoning completeness; terminal
capture gaps accumulate. A proven positive may return with incomplete coverage,
and its result retains the ending cursor, read time, evidence IDs and completeness.
Live assertions accept no `times`: reaching a producer-event prefix cannot prove
that another matching upload will not arrive. Calls block on new producer events,
never timer-poll old requests. The caller chooses the starting cursor and optional
deadline; no hidden timeout is added.

Cross-flow exact counts require the original closed recording. Start recording
before the real business action, establish its explicit end condition, then stop:

```ts
const recording = await net.record({match: {host: 'cm.bilibili.com'}})
// Perform the actual requested UI action and its observed end condition here.
await context.app.getByText('实际业务入口', {exact: true}).tap()
await expect(context.app.getByText('实际完成状态', {exact: true})).toBeVisible()
await recording.stop()
await bilibili.ad.billing({correlationId, event: 'show'})
  .toHaveBeenReported({recordingId: recording.recordingId, times: 1})
```

Those selector strings are author placeholders, not a verified Bilibili navigation
path. The author must choose the real trigger and sufficient end condition from
its requirements. Starting an empty recording immediately before the assertion
cannot recover earlier actions. The helper never opens a recording itself.
`recordingId` plus `times` forbids `afterSeq` and `timeoutMs`; it consumes
`net.request(match).wait({recordingId})` once, then counts decoded business events
across every captured flow in the fixed window. One HTTP upload may contain
multiple business events. Missing/mismatched windows, incomplete capture or
partial decoding reject exact proof. The result retains the complete window and
decoder evidence for every inspected flow, including uploads with no target event.
Explicit `bilibili.flow(id)` counts remain exact only within that one complete
flow and do not claim an entire business-action window.
`wiseFeedExpected` provides source-backed legacy expectation construction with
visible null-versus-absent semantics and without implicit type conversion.
It maps the legacy feed `client_ip`/`card_index` model. Popular's camelCase
`adInfo` uses the separate `wisePopularExpected` migration mapper, taken from
gradation_air `tests/ad/helper.py::generate_wise_ad_info`:

```ts
const popularExpected = wisePopularExpected(popular.items[5].smallCoverV5Ad.base.adInfo)
const inventoryBase = inventory.items[5].smallCoverV5.base
// Explicit source-case choices; the mapper never infers a platform.
const androidInventoryExpected = wisePopularExpected(inventoryBase.adInfo, {
  avId: inventoryBase.param,
})
const iosInventoryExpected = wisePopularExpected(inventoryBase.adInfo)
```

The required source fields are exactly `source`, `resource`, `index`,
`cardIndex`, `clientIp` and boolean `isAd`. They map to `src_id`, `resource_id`,
`idx`, `card_index`, `ip` and string `is_ad` (`"1"`/`"0"`); `network: "wifi"`
is a fixed expectation from that source helper, not observed connectivity.
Identifier values retain their number/string types; numeric values must be
safe integers. Missing fields, snake_case substitutes and invalid field types
are rejected. No extra feed defaults or `server_type` are added. Omitted `avId`
and numeric zero omit `av_id`; explicitly supplied string `"0"` remains present,
matching the source helper's zero comparison. This is a Popular source-semantics
migration, not a unified advertising data model.

Advertising assertions distinguish counting from comparing declared fields:

```ts
// Legitimate correlation/event/count-only assertion: expected is omitted.
await bilibili.ad.billing({ correlationId, event: 'show' })
  .toHaveBeenReported({ recordingId: recording.recordingId, times: 1 })
// Declared field comparison must use nonempty source-derived expectations.
await bilibili.ad.billing({ correlationId, event: 'show' })
  .toHaveBeenReported({ recordingId: recording.recordingId, times: 1, expected: popularExpected })
```

An explicit `expected: {}` rejects with `BILIBILI_AD_EXPECTED_FIELDS_REQUIRED`
before observing or decoding. The rule applies to advertising's top-level
field-comparison obligation, including explicit-flow assertions and UI reports;
Neuron's empty extended-field filter keeps its existing meaning. A field
comparison still requires the chosen correlation and event to match real decoded
reports. Count assertions retain every report with that correlation/event;
a field mismatch fails instead of being filtered out of the count. The exported
`advertisingReports` query helper can still explicitly filter by fields, but its
filtered result is not the assertion denominator. Scalar values compare by exact JSON type/value: Python's former
`str(value)` subset comparison is not applied automatically. If inspected decoder
evidence has numeric `is_ad` while this mapper emits a string, an author can
explicitly choose `{ ...popularExpected, is_ad: Number(popularExpected.is_ad) }`
for that report schema. This visible projection requires evidence for the target
type; the helper does not silently stringify or coerce reports.

Inventory's empty `ad_cb` and shared `src_id` do not establish a unique case
correlation. The mapper does not invent a report `request_id` from the response's
`requestId`. The ten reviewed offline Popular assets remain review-required
cases until their unique correlation, Mock rule, UI operations and actual report
acceptance are established. Mapper and assertion unit tests do not perform that
runtime admission.

`moss stream` consumes explicitly framed binary stdin through the shared
incremental gRPC reader and emits each decoded message before end-of-stream,
including zstd messages. Closing the input/transport controls cancellation.
Workbench `network.decodeFlow` currently decodes complete captured body evidence;
the CLI streaming test does not prove live workbench stream rendering.

## Immutable decoder context

The decoder manifest declares `contextSchema: "context.schema.json"`. Engine can
freeze an explicit workspace-owned JSON asset and invoke with that exact
reference; it materializes `context` into stdin under the installed version's
schema. No implicit latest/global descriptor is read. The context is a complete
DescriptorBundle returned by the descriptor commands. Business validation binds
the actual descriptor SHA-256, reference/source and complete import closure; failed
modules or source conflicts reject the decode. Output includes a metadata section
with the declared descriptor provenance. Engine records the immutable context
asset evidence ID/hash separately. A source label is declared provenance, not a
cryptographic attestation that the named remote endpoint was contacted.

## Workbench decoder boundary

The manifest declares `flow-details` → `flow decode`. Generic network.decoders
and network.decodeFlow select the installed enabled plugin explicitly. The Engine
authorizes workspace/flow, materializes complete owned body evidence and validates
the declared output. Foreign references fail; malformed/partial/unsupported
sections remain structured, while the original flow is always available.

Output is schemaVersion 1, the same flowId, status and sections with id/kind/title,
status, evidenceIds, JSON-object data and optional `{code,message}`. Known kinds:
metadata, grpc, neuron, moss, advertising. Render data as data. A hostname must
not choose a plugin. Metadata/raw-body identity and decoded HTTP evidence checks
remain enforced. Worker calls use the same decoder through attempt authorization.
A missing schema is a genuine `DESCRIPTOR_REQUIRED`, never a guessed message.

## App SDK bridge

Manifest `deviceBridges:[{id:"app-sdk",command:"sdk serve",schemaPath:"sdk.schema.json",devicePort:19820}]`
starts one package-leased subprocess. Engine owns native device routes, pairing,
request persistence and authorization; the child accepts only a literal loopback
IP endpoint supplied by that owner. Device port is 19820 through adb/hdc/usbmux
routes. No LAN listener is opened.

The child interoperates with kntr's existing JSON-RPC 2.0 string IDs and 4-byte
big-endian length frames (10 MiB maximum). It discovers tools dynamically and
validates args against their returned JSON Schemas. Tool names are group.name;
source-backed read/write effect policy belongs to this extension. Unknown/mixed
effects require mutation authorization in Engine. All tool groups remain
discoverable; no credentials or source code are embedded in core.

Stdin JSONL requests: `{requestId,operation:"connect"|"discover"|"call"|"lookup"|"close",
sessionId?,mode?:"dial"|"accept",address?,expectedSDKDeviceId?,tool?,params?,deadlineAt?}`.
Connect returns sessionId, state connected/unpaired, identity and tool schemas.
Accept emits a listening progress response, then waits for the SDK's register
notification. That registration contains a BUVID, which is not a native UDID;
without an explicit verified expected SDK identity it stays unpaired and refuses
invoke. Current kntr source has a passive listener; reverse registration is
verified against the goblin-x host protocol, not claimed deployed in that kntr
checkout.

Call returns settlement completed/not_dispatched/unknown and dispatched. Original
request IDs reach the SDK unchanged. Once bytes are sent, disconnect, cancellation
or a mismatched response produces unknown, closes the actual connection and
never retries. A returned SDK tool error remains returned data; a JSON-RPC error
preserves its code. Engine's host client also treats losing the child after
writing stdin as unknown. Close/cancel actually retires/reaps the owned process
group and releases the plugin version lease; uninstall while connected is busy.

The bridge durably records each invocation admission before sending App bytes and
saves the actual terminal response before writing it to Engine. Private receipts
live under `VILOX_STATE/app-sdk-receipts/<exact manifest hash>/`; they contain a
semantic request hash rather than another copy of the tool parameters. The same
session/request ID never invokes the App a second time. A changed payload fails
identity validation; an admission without a terminal receipt stays unknown.

`lookup` uses the original request ID, SDK session, tool, parameters and verified
`expectedSDKDeviceId`. It reads only that saved receipt, including from a fresh
bridge process, and never dials the App. The Engine entry is
`vilox app sdk reconcile --input-id INPUT` in the original workspace. A matching
terminal receipt is retained separately from the original interrupted input;
only its exact original device lane can be released. Original unknown history
is preserved. Receipt absence, source/manifest mismatch, a bridge exit, or a
lost reply before this journal received it cannot establish an effect or release
the fence. The native control observation is not refreshed by an SDK receipt.
Receipts from earlier extension packages are not invented or converted.

## Verification and limits

```sh
go -C engine test -race ./internal/extensions ./internal/netplane/bilibili/...
python3 -m unittest discover -s extensions/bilibili/tests
node --experimental-strip-types --test extensions/bilibili/tests/business.test.mjs
```

Tests use real loopback HTTP/TCP counterparts, arbitrary protocol disconnects,
a real built/installed extension subprocess, package enable/disable/remove,
CRC damage, malformed output and process cancellation/reaping. This is local
protocol and installation evidence, not authenticated internal-service or actual
App/device acceptance. No remote business system is modified by these tests.
AVIF preview emits an actual browser document and visibly reports decode failure;
container recognition alone does not certify successful image decoding.

Sources read without running their tools: supplied mitmproxy-addons management,
Hassan/hosts, grpcviewer and datamock implementations/bapis; gradation_air ad
helper/rules_store; kntr debug/goblinx protocol/server/tool schemas and BUVID
assembly; goblin-x device/bridge reverse registration. Secrets/CA are excluded.

## Streaming decoder host boundary

`decoders[].streamCommand` selects `flow stream` from this package's declared
commands. `extensions.Manager.OpenDecoderStream(ctx, pluginID, version,
decoderID, flow, immutableContextJSON, started)` acquires the installed exact-version
package and starts its real entrypoint. It returns a `DecoderStream` and the
validated init response. `Chunk(ctx, DecoderStreamChunk)` and
`End(ctx, sourceComplete)` exchange one JSONL request/response at a time;
`Close()` cancels and reaps the process group, then releases the version lease.
The production service supplies `started` to persist exact process birth before
init stdin; a failed callback reaps the child. `Done()`/`Err()` expose actual
process completion without polling. Caller cancellation/deadline governs the session; there is no fixed decoding
timeout. A disable/version change is checked under the registry mutation lock
through the first stdin write. A written request whose reply fails is reported
as `DecoderStreamError{Written:true}` and must not be replayed automatically.

The dedicated decoder protocol is independent of the App SDK bridge:

```json
{"type":"init","flowId":"fixture-flow","flow":{"flowId":"fixture-flow","url":"https://fixture.invalid/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel"}}
{"type":"chunk","flowId":"fixture-flow","chunk":{"flowId":"fixture-flow","sequence":"1","kind":"body","direction":"response","offset":"0","evidenceId":"authorized-evidence","hash":"verified-sha256-of-body","bodyBase64":"AAAAAAA="}}
{"type":"end","flowId":"fixture-flow","complete":true}
```

An optional `context` object belongs only to init. Its schema is the installed
`contextSchema`, and its descriptor closure/digest is verified by the business
CLI. Output has `{type,flowId,sequence,pending,terminal,complete,
sourceEvidenceIds,output}`. `output` uses the existing `flow.schema.json` sections.
A completed message spanning chunks cites every contributing evidence item;
refs from another direction or unsupplied evidence cannot enter a section.
A partial raw header/payload produces no message section. End with a pending
fragment or `complete:false` is terminal partial, never a complete decode.

Production inputs already exist in `netplane/stream_capture.go`: the owning
request/response capture publishes immutable `network_stream_body` evidence,
and the WebSocket pump publishes version-2 `websocket_frames` batches with
opcode, FIN, RSV1/2/3, mask, direction and payload facts. Each flow's chunk
sequence begins at 1; raw offsets advance independently per direction. The
host verifies sequence, offsets, bytes and hashes, while its caller must first
authorize the workspace, flow ownership and evidence refs. It must consume the
flow from its first chunk, rather than starting at an arbitrary durable event
sequence or reading an active capture prefix.

Moss gRPC framing uses the shared incremental reader (identity/gzip/deflate/zstd).
WebSocket data is reassembled using captured FIN/opcode facts; controls remain
separate sections. Captured permessage-deflate negotiation controls independent
sender dictionaries and context takeover. Unknown extensions/compression,
orphan continuations, malformed frames and terminal fragments produce explicit
partial diagnostics. Outer HTTP content encoding other than identity is not
stream-decoded by this entrypoint. Request/response headers in init must contain
the actual captured transport/upgrade negotiation.

`flowdecode.FlowStreamService` is the internal Engine owner. It fixes workspace,
principal, flow, exact contribution and immutable context at Open. Missing real
response/upgrade headers return `NETWORK_STREAM_DECODER_NOT_READY`. The service
consumes `Netplane.StreamState` tail cursors and Store wake notifications, reads
only flow-bound immutable chunk evidence, and persists independent init/output
evidence with source identities. Fixed-high Read pages expose a `resumeCursor`
for later publications; their evidence-copy reservations remain owned until the
RPC serializer invokes the returned release callback.

CloseSession, principal CloseOwned and Engine Close cancel/reap their owned
processes and drain accepted evidence writes. ResourceClosure records the exact
child process birth and process-group retirement. RecoverReadOnly observes that
birth and group without signalling, reconnecting or replaying old stdin. A
still-live or unidentified former process remains unresolved. A previously
durable successful end retains its complete source fact independently of process
retirement. Public RPC/Studio acceptance is tracked separately from these
service/installed-binary fixtures. No internal-service or device runtime
acceptance is claimed by them.

### Search/recommend response fixture audit

The exact Release search endpoint can be audited offline without changing App requests or Engine recording semantics:

```sh
python3 extensions/bilibili/testing/search_fixture.py audit <evidence.json> --output search-audit.json
```

The command exits 65 when no valid closed response is present. Import/generation is deliberately fail-closed and preserves source bytes:

```sh
python3 extensions/bilibili/testing/search_fixture.py import \
  --archive /path/to/closed-replay-archive.json \
  --case-id <frozen-input-id> --output /path/to/new-fixture-directory
```

A 502, incomplete/timeout flow, overlay-only SearchAll asset, or invented success metadata is rejected. Import does not claim UI, Wise, billing, or runtime business acceptance.
