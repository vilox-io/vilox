# Extension model

Vilox 0.6.9 uses one extension model for plugins, cases, and resources. Users
add a Git source, inspect its entries, preview workspace changes, and apply an
explicit plan. Authors declare dependencies in a case manifest and build
plugins against the public Go SDK. Each run records the plugin versions,
resource bindings, and frozen inputs it used so reproduce mode can verify and
restore that execution state. Workspace plugin settings remain workspace-owned
and are stored outside the run bindings.

The public repository carries the generic Engine, SDK, and public examples.
Private business implementations, internal protocol descriptors, credentials,
and business cases must remain in separate private repositories or internal
catalog sources.

## From source to run

The normal workflow has six steps.

| Step | Operation | Result |
| --- | --- | --- |
| Add a source | `catalog.source.add` | Vilox resolves the configured Git ref to a commit and scans one cached repository snapshot |
| Browse entries | `catalog.list`, `catalog.get` | Users see plugins, cases, and resources with exact revisions |
| Preview changes | `catalog.plan` | Vilox expands dependencies and lists installs, upgrades, removals, bindings, conflicts, and missing permissions |
| Apply the preview | `catalog.apply` | Vilox builds and installs packages, stages case and resource changes, then updates the workspace selection |
| Run cases | `run.start` | Vilox freezes the selected case inputs and bindings for that run |
| Reproduce or update | `run.rerun` | Reproduce uses the frozen inputs and recorded bindings. Current mode creates a new run from current workspace state |

## Unified extension sources

An extension source identifies a Git repository, a ref, and an optional
directory. `catalog.source.add` accepts four source kinds.

| `kind` | Directory scanned | Entry kinds |
| --- | --- | --- |
| `repository` (default) | `plugins/`, `cases/`, and `assets/` below `directory`, which defaults to the repository root | Plugins, cases, and resources |
| `plugin` | `directory`, which defaults to `plugins/` | Plugins |
| `case` | `directory`, which defaults to `cases/` | Cases |
| `resource` | `directory`, which defaults to `assets/` | Resources |

The `ref` defaults to `main`. A repository source allows a kind directory to
be absent. Each entry is an immediate, non-hidden child directory whose name
matches its manifest ID.

| Kind | Manifest | Entry directory |
| --- | --- | --- |
| Plugin | `plugin.json` | `plugins/<id>/` in a repository source |
| Case | `case.json` | `cases/<id>/` in a repository source |
| Resource | `asset.json` | `assets/<id>/` in a repository source |

A malformed entry appears in the source `problems` list while readable entries
remain available.

The source ID is stable and appears in dependency references and workspace
selections. The display name is presentation only. A catalog entry is
identified by `sourceId`, `kind`, and `entryId`, with `revision` pinning its
content. When Vilox synchronizes a source, it resolves the ref to a Git commit
and scans a cached snapshot of that commit. Refreshing a moving branch can
expose new content to later catalog reads. An existing workspace keeps its
recorded entry revisions until the user applies a new plan.

The public catalog operations separate discovery from workspace mutation.

- `catalog.source.add`, `catalog.source.remove`, and `catalog.sources` manage
  and inspect configured sources. Removing a source stops synchronization,
  invalidates the catalog cache, and clears every default publishing destination
  that refers to it. Installed entries and workspace selections remain in
  place.
- `catalog.caseSource.get` and `catalog.caseSource.set` read and change the
  default publishing destination for an application's cases. Browsing and
  installing cases includes every configured source. An explicit publishing
  destination takes precedence and must support case publication.
- `catalog.list` and `catalog.get` browse entries. `catalog.get` reads the
  current entry identified by source, kind, and entry ID. An optional
  `revision` checks the current revision and fails with
  `CATALOG_ENTRY_REVISION_MISMATCH` when it differs. It does not retrieve
  historical content by revision.
- `catalog.check` refreshes the catalog and compares installed entries with
  the current catalog. It checks the baseline digest for plugins and cases and
  the declared version for resources. Each result is `current`, `update`,
  `unreadable`, or `removed`.
- `catalog.plan` and `catalog.apply` calculate and commit explicit workspace
  changes.

## Versions, revisions, and updates

Plugins and resources declare semantic versions in their manifests. Plugin
versions are immutable after installation. A plan rejects different content
for an installed plugin ID and version with the
`plugin-version-content-conflict` conflict, and installation returns
`PLUGIN_VERSION_CONTENT_CONFLICT`. Authors publish changed plugin content under
a new version.

Cases have no version field. Their catalog revision is a content digest over
`case.json` and the files listed in `files`. A resource catalog revision is the
`sha256:` digest of `asset.json`. The actual resource content has a separate
`resolvedRevision`, which is a Git commit for repository content or a content
digest for inline content. Updating branch data changes the resolved revision
even when `asset.json` stays unchanged.

Version constraints select from the chosen catalog snapshot and compatible
entries already installed in the workspace. A source snapshot exposes the
current entry for each identity. A range does not retrieve old versions from
Git history.

`catalog.check` reports available changes. Updating a workspace selection
requires a new `catalog.plan` and `catalog.apply` call, so selected entry
revisions stay recorded until the user approves the change.

## Declaring dependencies in a case

A case package declares its requirements in the `dependencies` array of
`case.json`. The two declarations used by this guide are shown first with
single quotes for readability.

- `{kind:'resource',id:'sample-users',as:'users',policy:'fixed'}`
- `{kind:'plugin',id:'json-tools',version:'>=1.0.0 <2.0.0',actions:['json.merge']}`

`case.json` is JSON, so the same fields use double quotes in the manifest.

```json
{
  "dependencies": [
    {"kind": "resource", "id": "sample-users", "as": "users", "policy": "fixed"},
    {"kind": "plugin", "id": "json-tools", "version": ">=1.0.0 <2.0.0", "actions": ["json.merge"]}
  ]
}
```

Both entries omit `sourceId`, so they resolve in the same catalog source as
the case. The public community repository provides both entries. It supplies
`sample-users` as an inline dataset and `json-tools` with the `json.merge`
action. The alias declared in `as` is the name a case uses to read the
resource. For the declaration above, use
`ctx.data.json('users', 'content.json')`. A compatible `1.x` plugin available
in the selected snapshot satisfies the range.

| Field | Applies to | Meaning |
| --- | --- | --- |
| `kind` | All dependencies | One of `plugin`, `resource`, or `case` |
| `id` | All dependencies | Catalog entry ID, matching the manifest ID and directory name |
| `sourceId` | All dependencies, optional | Configured catalog source ID. Omitting it selects the source that provides the parent entry |
| `version` | Plugins and resources, optional | Semantic version constraint. `>=1.0.0 <2.0.0` is an AND range with a lower bound and an upper bound |
| `revision` | All dependencies, optional | Exact catalog revision that constrains resolution beyond the version |
| `actions` | Plugins, optional | Action IDs the selected plugin manifest must declare. `json.merge` requires that action |
| `as` | Resources, optional | Workspace-unique input alias. Defaults to `id`. The example above uses `as: "users"` and reads `ctx.data.json('users', 'content.json')` |
| `policy` | Resources, optional | `fixed`, `track-branch`, or `follow-build`. Defaults to the resource's `defaultVersionPolicy`. Inline resources always use `fixed` |

Dependency resolution expands case dependencies recursively, including nested
`case` dependencies. Plugin and resource manifests do not declare dependency
edges in 0.4.0. Resolution rejects cycles with `CATALOG_DEPENDENCY_CYCLE`,
missing plugin actions with `CATALOG_ACTION_MISSING`, version conflicts, and
duplicate resource aliases. A workspace selects one version per plugin ID. An
installed entry that matches the dependency identity, satisfies every version
constraint, and declares every required action is reused.

Changing or removing an entry that a selected case depends on requires a
reviewed update to that case. When the case's own catalog revision stays the
same, `catalog.plan` adds the affected case to the plan so its updated
dependency lock is visible for review. Removing a required dependency or
changing it while the dependent case needs a new revision fails with
`CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE` unless the plan includes that case
update. If the workspace or plan changes after preview, apply rejects the
stale or incomplete plan instead of relocking related cases silently.

## Planning and applying changes

`catalog.plan` returns explicit items and resource bindings. Install, mount,
upgrade, and remove items carry the exact entry reference and revision. The
result records conflicts and missing permissions. When a mounted resource upgrades, the
plan carries its existing input binding forward even when no case requests it
again.

`catalog.apply` takes that plan and rechecks it against the current workspace
before staging workspace changes. The operation prepares source plugins by
compiling vendored Go packages, verifies package digests and protocol
compatibility, and installs immutable plugin packages. It then stages case
file writes and deletions, prepares inline resource content and mounts, and
saves the new workspace selection.

Publishing, or installing or upgrading an executable `plugin` entry through
`catalog.apply`, requires the local operator; MCP callers receive
`HUMAN_REQUIRED` for those plans. Publication uses a separate one-item plan
with empty bindings. Engine checks the credential's HTTPS origin before
collecting files. On apply it compares the resolved project, branches, policy,
writer, effective mode, file actions, content digests and original remote
commits with the reviewed preview. Publication skips workspace selection
writes. A partial receipt records the confirmed writes and the failed step,
including the remote branch and any completed commit so the author can
continue there. An unknown receipt means a write reached the transport without
a verifiable receipt; its branch and any confirmed commit are recorded, and the
remote repository state must be checked before any further action. Neither
partial nor unknown results are retried automatically.
See [Review and submit](catalog-sources.en.md#review-and-submit).

If staging a case or resource change fails, the previous case files and
resource mounts are restored and the workspace selection keeps its previous
entries. Immutable plugin packages installed earlier in the same operation can
remain available for reuse by a later plan.

Plugin installation, version selection, enablement, configuration and removal
belong to the selected workspace. Both local packages and catalog installs
use the same version lock. Identical immutable package files can be shared on
disk. Disabling or removing a plugin in one workspace leaves the other
workspace's selection intact. A dependency of an enabled case must be changed
through a plan that also addresses that case.

`plugin.remove` removes only the plugin entry from the current workspace and
drops the resource bindings owned by that plugin in the same workspace. It
fails with `CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE` when an enabled case in the
workspace still depends on the plugin. It does not delete package files from
disk, and the engine does not automatically clean up unreferenced package
files. Earlier runs keep their exact plugin references in `bindings.json`;
their reproduction can continue to use the matching immutable package file
while it remains on disk.

`plugin.list` includes disabled plugins. Only enabled actions appear in the
invocation surfaces. Every catalog query and plugin call carries its workspace.
A local named account can be shared explicitly with `plugin.account.bind`.
Unbinding restores the workspace's own values. Account management operations
list affected workspaces and refuse to remove accounts in use.

## Resources and version policies

A resource manifest is `asset.json`. It identifies the resource with `id`,
`kind`, `name`, and `version`, with an optional `description`. Supported
resource kinds are `protocol`, `code`, `knowledge`,
`protobuf-descriptor-set`, `mock-rules`, and `dataset`.

Resources have one of two content forms.

| Form | Manifest fields | Materialization |
| --- | --- | --- |
| Inline | `content` containing a JSON object, array, or string | Objects and arrays become `content.json`. Strings become `content.txt`. The policy is always `fixed` |
| Repository | `repository`, optional `branch` and `directory`, and `defaultVersionPolicy` | Content is read from the resolved Git commit below the optional directory |

Each policy determines when the engine binds concrete content.

| Policy | Resolution point | Stored revision and failure behavior |
| --- | --- | --- |
| `fixed` | At mount preparation | Inline content stores the `sha256:` digest of its materialized bytes. A Git-backed binding requires a concrete commit in `resolvedRevision` and returns `RESOURCE_FIXED_REVISION_REQUIRED` when it is absent |
| `track-branch` | When mounted and for each new run | Mount preparation resolves the configured `branch`, or the repository default branch when `branch` is omitted, to a commit. Each new run repeats that resolution. With `directory`, the resolved revision is the latest commit affecting that directory. The run stores that commit in `resolvedRevision` |
| `follow-build` | During build or run resolution | Maps the resource ID to a commit supplied by build input. A new run requires build input and a non-fallback mapping. Failures include `BUILD_INPUT_REQUIRED`, `BUILD_REVISION_NOT_FOUND`, and `BUILD_REVISION_FALLBACK`. The resolved commit is stored in `resolvedRevision` |

`fixed` reuses the concrete revision recorded by the mount. `track-branch` and
`follow-build` resolve a concrete revision for each new run, from the branch
head or from build input. Reproduce mode uses the stored `resolvedRevision`
from the original run.

A workspace resource binding contains `input`, `entryRef`, and
`versionPolicy`, with `resolvedRevision` once the policy resolves a concrete
revision. A run binding records the resolved revision. For case reads, `input`
is the alias from the case dependency, such as `users` for the `sample-users`
resource. Plugin actions can declare named resource inputs
represented as `pluginId:action/input`.

An action declares resource inputs in `resourceInputs` with `name`, `accepts`,
`required`, and an optional `description`. A binding for an action input uses
the key `pluginId:action/input`.

When a case calls a plugin action through `ctx.plugin.call`, the engine uses
the plugin and resource bindings frozen in `runs/<runId>/bindings.json`. It
does not re-resolve the current workspace resource selection. A direct
`plugin.invoke` is workspace-scoped and resolves the action's declared inputs
from the current workspace binding. For a `follow-build` input, pass the build
identity in the top-level `app` object (`platform`, `source`, `build`,
`commit`, and `path`) rather than inside `input`. The build identity is not
carried by the CLI `--app` flag used by action projections, which selects a
workspace `appId`, so use `plugin invoke --json` to supply `app`. An unbound
required input fails with `PLUGIN_ACTION_RESOURCE_INPUT_UNBOUND`. The engine
also rejects caller input that tries to occupy a host-injected resource field.

The injected `ctx.data` reader exposes four methods to cases.

```ts
const users = await ctx.data.json('users', 'content.json')
```

The reader also provides `bytes(input, path)`, `text(input, path)`, and
`csv(input, path)`. The first argument is the bound input alias. The second is
a path within that resource. The engine reads the revision frozen in the run
bindings, so a later workspace mount or branch change does not alter an
existing run or a reproduce rerun.

## Run snapshots and restore

At `run.start`, Vilox resolves the selected plugin, resource, and case
bindings, writes them into the run directory, and freezes the execution input.

| Path under `runs/<runId>/` | Contents |
| --- | --- |
| `bindings.json` | Exact plugin entry references and versions, resource bindings with `versionPolicy` and `resolvedRevision`, and case references whose `revision` is the catalog install baseline |
| `inputs/snapshot.json` | Frozen Worker snapshot collected for the run |
| `inputs/manifest.json` | Paths, kinds, sizes, and digests of frozen case input files |
| `inputs/files/...` | Case sources, helpers, data, baselines, Mock files, and scene inputs |
| `inputs/workspace/` | Private execution copy removed when this run finishes |

In `bindings.json`, `cases[].revision` records the catalog revision installed
as the workspace baseline when the case was selected or updated. It identifies
the catalog selection, and it is not a content digest or byte snapshot of the
case files executed by the run. The execution input is frozen separately: the
exact case sources, helpers, data, baselines, Mock files, and scene inputs are
stored under `inputs/files/...`, the exact Worker snapshot is stored in
`inputs/snapshot.json`, and `inputs/manifest.json` records the frozen paths,
kinds, sizes, and SHA-256 digests. The run executes from `inputs/workspace/`,
assembled from those frozen bytes.

`bindings.json` does not contain workspace plugin settings, and plugin
settings have no workspace-free global scope. For every plugin subprocess
launched in a workspace, the engine reads the current workspace's
`plugin_settings` store document or the local account explicitly bound to that
workspace. When the manifest declares top-level settings, it sets
`VILOX_PLUGIN_SETTINGS_JSON` to a JSON object that contains only the declared,
set settings values, or `{}` when none are set. Because this value is read on
each process launch, changing workspace plugin settings can affect later plugin
calls in an active run and a `mode: reproduce` rerun, while the plugin version
and resource revisions remain frozen.

Vilox records each locked resource snapshot under a key derived from source,
entry ID, catalog revision, and `resolvedRevision`. Inline resources keep
their materialized bytes in that snapshot. Git-backed resources resolve
content from the engine's Git cache at the locked commit, fetching the commit
when needed. The run directory records the binding. Reproduce requires a
matching locked snapshot whose content can be resolved. It verifies stored
inline bytes against their recorded digest.

The run executes from the staged workspace and uses its recorded bindings.
Editing workspace files after start does not change what that run executes.
Workspace updates likewise leave an active run's plugin and resource choices
on its recorded versions. Removing a plugin from the workspace clears only
that workspace selection and its resource bindings; the immutable package
file stays on disk, so a run with those recorded bindings can still reproduce
while that exact package version and digest remain available.

`run.rerun` provides two modes.

- `mode: reproduce` is the default. Each run copies the original Worker
  snapshot and verified input files into its own archive, creates its own
  execution workspace and reuses the recorded bindings and resource revisions.
  A reproduce run requires the exact plugin version and package digest to be
  installed and a matching locked resource snapshot with resolvable content
  for the recorded source, entry ID, catalog revision, and resolved revision.
  It reads archived case inputs independently of the current case selection.
  Missing plugin packages or
  unavailable locked resource content stop the request with
  `RUN_REPLAY_BINDINGS_MISSING`. Missing or damaged archived inputs stop it
  with `RUN_REPRODUCE_INPUTS_UNAVAILABLE`. Workspace plugin settings are not
  archived with the run and are still read from the current workspace when
  plugin processes start.
- `mode: current` reruns the selected cells, or the failed, unstable,
  unverified, interrupted, and blocked cells when no cells are supplied. It collects case
  input from the current workspace, resolves current plugin and resource
  bindings, and creates a new run with the original repeat count, random seed,
  and ordering choice.

`run.rerun` accepts an optional `deviceMap` from original device IDs to local
device IDs. Mapped devices must have the same platform and device kind, and
the mapping must be explicit. `cells` are selected by original device IDs
before the mapping is applied.

Reproduce mode checks availability and uses the recorded setup. Plugins must
be installed with the exact version and package digest, and Git-backed
resources must resolve the exact locked commit. Missing plugin packages or
unavailable locked content must be restored or made reachable before the
rerun can proceed.

`run.export` requires a terminal run, including when exporting just one cell.
A full export preserves the run verdict. A subset aggregates all attempts of
the selected cells and includes cleanup errors for their devices.
The `.vilox.zip` contains `bundle.json`, `bindings.json`,
the frozen inputs and snapshot, inline resource contents, results, and
selected attempt evidence. Git-backed resources and plugins retain exact
locks in the archive. Their Git objects and installed packages must be
available on the target before reproduction.

`run.import` validates archive paths and bindings and restores the archive
under `runs/<fresh local run ID>`. It returns `runId` for that new local run
and `sourceRunId` for the run ID recorded in the archive, along with imported
case paths and Mock files. Inline resources travel with the archive. Import
does not install plugins or start a rerun. Plugin installation, test
execution, and proxy changes remain explicit later actions. The returned
`runId` can be passed to `run.rerun`.

`run.report` returns the versioned `RunReport` (`version: 1`) for a terminal
run. Omitting `cells` reports every planned pair; supplying exact
`{caseId, deviceId}` pairs reports all attempts for those cells. Each cell
keeps its original status, duration, sanitized `errorCode`,
`evidenceIncomplete`, `cleanupErrors`, and attempts; each attempt carries only
attempt-relative evidence references. The view exposes no workspace root,
assertion body, or file handle and never writes or triggers notifications. The
standalone [JUnit example](../sdk/plugin/examples/junit/README.md) reads only
this JSON and writes JUnit XML. `run.get` with `includeComparisons: true` adds
per-cell `comparisons` (`segment`, `reason`, `providers`, `stable`) and device
comparison segments for terminal runs; live details omit them.

Project transfer uses a separate archive. `workspace.export` and
`workspace.import` carry portable project files, cases, Mocks, applications,
`captureHosts`, `backendOrigins`, and the portable system-dialog policy. Plugin
settings, run history, extension selections, resource bindings, device
preparation, and environment variables are managed separately from the
workspace file archive.

## Plugin protocol and SDK

Plugins are ordinary executables running in a separate process. Other
languages can implement the same protocol, and the Go SDK provides the
reference framing in [sdk/plugin](../sdk/plugin/README.md).

### Manifest contract

A plugin package has `plugin.json` at its root. The current manifest uses
`schemaVersion` 2, `kind: "cli"`, a semantic `version`, identifiers for the
plugin and command namespace, and a relative entrypoint path. `commands`
declares every invocable command name and `actions` binds each stable action
ID to a declared command.

Each action declares `id`, `name`, `effect`, `command`, optional `guard`, and
optional JSON Schemas for `input` and `output`. Effects are `read`, `write`,
`execute`, and `admin`. The engine validates action input and output against
the declared schemas. The manifest rejects unknown fields, undefined command
references, invalid action contracts, and invalid requirements. Installed
package validation also requires the entrypoint and every declared decoder
schema file to exist. See the [plugin reference](plugins.md) for the complete
manifest field list.

A non-read action may set `guard` to `confirm`. After reviewing a specific
call, the local operator passes `confirm: true` at the top level of
`plugin.invoke` or uses `--confirm` on the projected CLI command. Guarded
actions also require `expectedVersion` to pin the reviewed plugin version; the
projected CLI command supplies the listed plugin version unless
`--expected-version` overrides it. The Engine rejects a missing confirmation
with `PLUGIN_ACTION_CONFIRMATION_REQUIRED`, a missing `expectedVersion` with
`PLUGIN_ACTION_VERSION_REQUIRED`, and a changed version with
`PLUGIN_ACTION_VERSION_CHANGED` before invoking the command. Only the local
operator can approve `confirm: true`; MCP callers receive `HUMAN_REQUIRED`.
Cases cannot approve guarded actions. `plugin.install` and `context.publish`
also require the local operator; `context.publish` requires `confirm: true`
and validates `expectedVersion` when supplied. MCP projects only the methods
and actions present in the public contract mapping, so `plugin.install` and
`context.publish` are not exposed there. The [loopback notification
example](../sdk/plugin/examples/notify-loopback/README.md) shows a guarded
action with an explicit preview, operator confirmation and partial or unknown
receipts that are not retried.

`requires.env` declares the environment variables a plugin needs. During
invocation, the engine adds only declared workspace variables to the process
environment. A missing required variable fails before the process starts.
Declared values are available for injection, and read responses omit
credentials and secret values.

`requires.settings` refers to keys declared in the top-level `settings` array.
Mark a key as required to check its value before launch. Plugin settings belong
to a workspace and never fall back to a workspace-free global setting. The
engine reads the current workspace `plugin_settings` document or explicitly
bound local account and injects the declared top-level settings values through
`VILOX_PLUGIN_SETTINGS_JSON`, using `{}` when none are set. A missing required
value fails before the process starts.

### Studio actions

An action can declare a host-rendered form in `ui`. A `page` action opens
from the installed plugin row and can be pinned by the user in a workspace.
Contextual actions open on a run, a selected request, a conversation, or the
settings page. The [manifest guide](plugins.md) lists the placement and field
contracts. Inputs follow the existing action schema. The `json` control sends
a parsed JSON value. A string `resultKey` enables a copyable text preview.
The current-workspace settings form edits only that workspace's
`plugin_settings` and is available when the workspace enables a healthy
installation. Host-injected
device and resource fields cannot be declared as editable form fields.

### Process protocol

The engine starts the declared executable, or the declared runtime with the
entrypoint path, and passes the words of the declared command name as
arguments. For example, a command named `greet user` receives two arguments,
`greet` and `user`. For standard single-object commands, `Commands.Run` joins
those arguments with single spaces to look up a key in the SDK's
`plugin.Commands` map. The `descriptor` and `streamCommand` protocols are
independent and must not be passed to `Commands.Run`.

Standard commands exchange one JSON object per invocation. Actions, unary
decoders, `resolveApp`, `context`, and `environment` use this protocol.

- Standard input contains exactly one JSON object. Arrays, scalars, `null`,
  empty input, multiple objects, and trailing data are rejected.
- Standard output contains exactly one JSON object followed by a newline.
  Diagnostics and errors belong on standard error.
- Current protocol limits are 64 MiB for the request and 64 MiB for the
  response, exported as `types.RPCRequestBytes` and
  `types.RPCResponseBytes`.
- The Go SDK decodes JSON numbers as `json.Number`, preserving large integer
  and decimal precision when values pass through unchanged.
- A successful command exits with status 0. `plugin.Commands.Main` exits with
  status 1 after an error.
- Cancellation sends `SIGTERM` to the process group. Handlers receive a
  cancelled context and must observe `ctx.Done()` and return promptly.
- The engine rejects undeclared command references before launch and validates
  declared action schemas at the host boundary.

`plugin.ErrorCode` carries a stable, non-sensitive plugin failure code. When a
handler returns an `ErrorCode` or an error wrapping it, `Commands.Main` writes
exactly one stderr line, `VILOX_PLUGIN_ERROR=<CODE>`, and exits with status 1.
When a plugin process exits non-zero, the engine checks the complete captured
stderr. It recognizes the code only when that stderr matches
`^VILOX_PLUGIN_ERROR=([A-Z][A-Z0-9_]{1,95})\n?$`. Any additional stderr byte
prevents recognition. On a match, the engine reports its generic process
failure code, such as `PLUGIN_COMMAND_EXECUTION_FAILED`, and exposes the plugin
code as its detail. Without a match, only the generic failure code is reported,
or the stderr-truncated code when stderr exceeds the 64 KiB capture limit.
Custom `descriptor` and JSONL dispatchers can return an `ErrorCode` through
`plugin.Main` to share these diagnostics and signal cancellation.

The manifest `descriptor.command` is an independent argv protocol. The engine
invokes the declared command words followed by `--commit <sha>`, with empty
standard input, and reads one JSON object `{"file":"<path>"}` from standard
output. For a command named `descriptor`, argv is
`["descriptor", "--commit", "<sha>"]`. The command must be declared in
`commands`. `Commands.Run` cannot handle it because it expects `args` to
contain only the command name and requires one JSON object on stdin. Dispatch
`descriptor` inside `plugin.Main` before `Commands.Run`, as shown in the
[sdk/plugin README](../sdk/plugin/README.md).

Decoder entries in `plugin.json` declare a unary `command`, a decoder output
schema, and an optional `streamCommand`. The unary decoder path uses the
standard single-object protocol. `streamCommand` is an independent JSONL
protocol. The engine starts the process with `strings.Fields(streamCommand)` as
argv, then exchanges one JSON object per line for `sdk/stream.DecoderStreamRequest`
(`init`, `chunk`, and `end`) and `sdk/stream.DecoderStreamResponse` frames.
`sdk/stream` defines the frame types and `DecoderStreamCursor` continuity
helpers, not a command dispatcher. Do not pass `streamCommand` to
`Commands.Run`.

Pass `stream: true` to `net.decode` to use a declared stream command for an
already captured HTTP flow. The host verifies the exact bound plugin version
and package digest plus the workspace, device, attempt, and flow before
delivering bytes. It splits the captured request body followed by the captured
response body into ordered 256 KiB body chunks, with a per-flow sequence and
per-direction offsets, then sends an end frame. Offsets describe archived body
positions, not original network packet boundaries. This path supplies
captured HTTP body chunks only and does not publish live capture chunks or
WebSocket frame batches.

The stream process uses the `sdk/stream` JSONL protocol and runs the declared
`streamCommand`. The host validates each response and aggregates its sections
into a `FlowDecodeOutput` result. Decoded sections from an incomplete capture
remain visible with `partial` status.

### Protocol version and root SDK version

Three version lines stay distinct.

| Value | Current setting | Purpose |
| --- | --- | --- |
| Engine plugin protocol | `2.0.0` | Communication contract between the host and a plugin command |
| Plugin manifest format | `schemaVersion: 2` | Structure of `plugin.json` |
| Product and SDK release | `v0.6.9` for Vilox 0.6.9 | Author build dependency and versioned public SDK |

The root Go module is `github.com/vilox-io/vilox`. Authors targeting Vilox
0.6.9 use the release tag `v0.6.9` and declare Go 1.26 or newer. The author
template uses this module definition.

```go
module example.com/my-plugin

go 1.26.0

require github.com/vilox-io/vilox v0.6.9
```

Public SDK packages live under the root module.

| Package | Purpose |
| --- | --- |
| `github.com/vilox-io/vilox/sdk/plugin` | Command dispatch, one-object stdin and stdout framing, signal cancellation, and exit handling |
| `github.com/vilox-io/vilox/sdk/types` | Shared generated protocol types and RPC byte limits |
| `github.com/vilox-io/vilox/sdk/stream` | JSONL decoder stream frames and continuity helpers |
| `github.com/vilox-io/vilox/sdk/network` | Shared network content decoding and environment validation |
| `github.com/vilox-io/vilox/sdk/protodescriptor` | Shared protobuf descriptor parsing |

Plugin authors import the public `sdk/...` packages from the root module. The
host implementation lives in the nested `engine/` module and stays behind the
process protocol. `sdk/plugin` depends only on the standard library and
`sdk/types`.

An optional `minProtocol` field declares the minimum host protocol required by
a plugin. Compatibility requires the same major protocol version and a host
minor version at least as high as the declared minor version. The engine
returns `PLUGIN_PROTOCOL_INCOMPATIBLE` when that check fails.

### Author workflow

Once the matching SDK tag is published, create a plugin from the 0.6.9 template, vendor its dependencies, validate the
manifest, and build an installable package.

```sh
vilox plugin create hello-world
cd hello-world
GOWORK=off go mod tidy
GOWORK=off go mod vendor
vilox plugin check .
vilox plugin build .
```

`vilox plugin create` writes `plugin.json`, `go.mod`, and `main.go` using the
`v0.6.9` root SDK; the generated `go.mod` already requires
`github.com/vilox-io/vilox`, so no `go get` step is needed for a fresh
scaffold. For an existing module, use `GOWORK=off go get
github.com/vilox-io/vilox@<release-tag>` at the target release tag before
tidying. `vilox plugin check` validates the source
manifest without requiring a compiled entrypoint. Its `check` object shows the
CLI and protocol versions, protocol compatibility, the declared root SDK
requirement if present, and each action's caller fields, host fields and
output schema. `vilox plugin build`
compiles the source into an installable package directory.

`go.mod` and `vendor/modules.txt` should pin `github.com/vilox-io/vilox` to
the published release tag. Do not rely on a `replace` directive or a local
checkout path for a distributable plugin. Source builds run offline with
`CGO_ENABLED=0`, `GOFLAGS=-mod=vendor`, `GOWORK=off`, `GOPROXY=off`, and
`GOTOOLCHAIN=local`, and require `vendor/modules.txt`. Commit `go.mod`,
`go.sum`, and the generated `vendor/` tree, including `vendor/modules.txt`,
with the plugin source so the engine can rebuild it offline. The build cache
accounts for source contents, manifest ID and version, host operating system
and architecture, Go environment and toolchain, and build flags.
