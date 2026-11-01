# Vilox Hub

Hub is an optional team scheduler and private source/report archive. Local Vilox
continues to work without it. This service uses `contracts/hub.schema.json`, an
independent `vilox-hub/1` protocol; it does not implement GoblinX worker endpoints
or add remote methods to the local native protocol.

## Build and start

From `engine/`:

```sh
go build -o /absolute/output/vilox-hub ./cmd/vilox-hub
/absolute/output/vilox-hub serve --config /absolute/private/serve.json
```

The private configuration file must have no group/world permissions (normally
`0600`). Supply every operational value; there is no default listener or key.

```json
{
  "root": "/absolute/private/hub-state",
  "ownerId": "site-owner",
  "ownerToken": "OPERATOR_GENERATED_RANDOM_SECRET_AT_LEAST_32_CHARACTERS",
  "schema": "/absolute/checkout/contracts/hub.schema.json",
  "listen": "127.0.0.1:9443",
  "leaseSeconds": 60,
  "heartbeatSeconds": 30,
  "maxArtifactBytes": 16777216
}
```

Generate distinct random credentials for the site owner, each human principal,
and each machine; do not copy the illustrative text above into deployment. The
root is locked to one writer, with SQLite WAL/FULL durability and private
content-addressed artifact files. The owner identity and credential must match
when reopening existing state. HTTP is accepted only on a literal loopback
address. A non-loopback listener requires explicit `tlsCert` and `tlsKey` paths;
clients verify HTTPS normally and do not follow redirects. The service prints
its actual bound address. SIGINT/SIGTERM drains the owned HTTP server and closes
the database; it does not cancel local Engine runs or free uncertain leases.

## API and permissions

All requests are `POST /v1/rpc` with `Authorization: Bearer <credential>`:

```json
{
  "protocol": "vilox-hub/1",
  "requestId": "retained-original-id",
  "method": "tasks.submit",
  "teamId": "team_id_from_create",
  "projectId": "project_id_from_create",
  "params": {
    "caseVersionId": "version_id_from_publish",
    "priority": 20,
    "platform": "android",
    "capabilities": ["act.tap"]
  }
}
```

The schema defines every request, result, error code and HTTP status. Unknown
fields fail validation. Responses contain exactly one of `result` or `error`.
Errors carry `code`, `category`, `effect`, `retryable`, and a human description.
An error's effect concerns that Hub request; a task's original Engine result is
recorded separately. No client automatically retries mutations.

| Methods | Access and behavior |
| --- | --- |
| `teams.create` | Explicit site owner creates a team. |
| `members.put/remove/list` | Site owner or that team's admin; persistent admin/editor/viewer grants. Editors/viewers have explicit project IDs. A principal can join multiple teams with the same credential. Removal immediately blocks private reads and cached receipts. |
| `projects.create/list` | Team admin creates; readers see only their authorized projects. |
| `agents.register/list` | Team admin provisions a machine credential and project grants. |
| `agents.heartbeat` | Registered machine publishes actual devices/capabilities and explicit local deployments. A hardware identity cannot be taken by another agent/team. |
| `devices.list` | Project reader sees only devices of machines assigned that project, last report time, heartbeat freshness and Hub ownership. These are reported facts, not a promise that Engine will admit a run. |
| `versions.publish/get/list` | Editors publish immutable original TypeScript case/mock sources. Readers download by version ID and SHA-256. No mutable "latest" alias or alternate Mock matcher is introduced. |
| `tasks.submit/get/list` | Project editor submits; reader inspects current task and original result. Optional `hardwareId` is exact; it never falls back to another device. |
| `tasks.cancel` | Project editor requests cancellation. Pre-dispatch work finishes as cancelled. Dispatched work retains its original lease/run until actual local closure. |
| `tasks.claim/owned/dispatch/renew/bind/cancelDispatch/complete` | Only the registered owning machine. Claim is atomic, ordered by priority descending then submission time/id, and requires a fresh device report, matching capabilities/platform/hardware and a deployed case version. |
| `artifacts.put/get` | Only the original lease's agent uploads; authorized project readers download original bytes and integrity metadata. No public artifact URL or unauthenticated bucket. |
| `requests.get` | Reads only this principal's original receipt and rechecks current team/project permissions. Site owner may omit team/project to recover a lost `teams.create` receipt. |
| `outbox.list/ack` | Project readers inspect immutable task-transition snapshots; editors acknowledge. No notification is sent externally. |
| `reports.daily` | Counts the current states/outcomes of tasks **created on the requested UTC day** in the authorized project. It is not a count of runs completed during that day. |

Provisioning order is `teams.create`, `projects.create`, `members.put` and
`agents.register`, then `versions.publish`. Keep each returned ID and original
request ID. The CLI can make these same calls:

```sh
/absolute/output/vilox-hub rpc \
  --url http://127.0.0.1:9443 \
  --schema /absolute/checkout/contracts/hub.schema.json \
  --token-file /absolute/private/owner-token \
  --method teams.create --request-id team-create-001 \
  --params '{"name":"Mobile QA"}'
```

Use `--team` and `--project` for scoped methods. For credential-bearing params,
use a private `--params-file /absolute/private/member-or-agent.json` instead of
putting secrets in shell arguments. There is no built-in token rotation: to
replace a credential, provision a distinct principal and revoke the old grant.
Machine project grants can be replaced explicitly with `agents.register`.

## Pair each execution machine

A shared case version is **not** a globally executable frozen hash. Engine's
frozen definition includes the local workspace identity. The machine operator
downloads/reviews the shared original source and Mock versions, uses existing
local Vilox collection/review/freeze operations, then explicitly configures the
deployment mapping. Hub does not freeze, qualify or alter tests on the user's
behalf, and does not prove source equivalence from a configured hash.

```json
{
  "hubUrl": "https://hub.example.invalid",
  "tokenFile": "/absolute/private/this-machine-token",
  "schema": "/absolute/checkout/contracts/hub.schema.json",
  "teamId": "team_id_from_create",
  "engineSocket": "/absolute/operator-owned/engine.operator.sock",
  "projects": {
    "project_id_from_create": {
      "workspaceId": "this_machine_local_workspace",
      "definitions": {
        "shared_case_version_id": "64_lowercase_hex_characters_from_local_freeze"
      }
    }
  },
  "pollSeconds": 5
}
```

```sh
/absolute/output/vilox-hub agent \
  --config /absolute/private/agent.json \
  --state-root /absolute/private/this-agent-producer
```

The producer directory must be private (`0700`) and enforces one local process.
Keep this same directory across restarts; its fsynced archive journals are part
of the original request ownership, not a disposable cache. `--once` performs one tick
and leaves active work owned for later reconciliation. An error exits visibly;
restart with the same mapping/credentials to read original work. A deployment
mapping change cannot silently rebind an active lease.

The agent talks only to the existing local public Engine operator UDS:
`device.list`, `run.start`, `request.status`, `run.status`, `run.cancel`,
`report.get`, `report.export`, `report.exportRead`, and `report.exportClose`. It has no provider/native input/install/release endpoint. It
advertises only devices whose raw Engine facts prove present, connected,
native/program ready, unfenced and without an active input/hold. The final
local Engine permissions, frozen capability/app admission, and device Authority
still decide whether a run can start. A Hub lease never overrides them.

## Original requests, cancellation and unknown results

Every mutating request is persisted by principal and original request ID,
including rejections. The same payload returns the exact stored response; a
different payload with that ID is rejected. Receipts, tasks, versions, results
and transition snapshots have no time-based deletion in this version. Their
lifetime is the private service root; there is no hidden 256-entry or TTL cache.

Before `run.start`, Hub durably records one Engine request ID in the same dispatch
transaction. Run/cancel/export/close IDs use the public Engine
`timestampMillis:nonce` format and the real wall clock; they are generated once,
never regenerated on a retry or derived from a task/lease hash. A lost dispatch
reply does not authorize local execution. After that checkpoint, a restarted
agent queries `request.status` for that original request and never repeats
`run.start`. Cancellation uses a separate durable original `run.cancel` request
ID with the same rule. Expiry changes a lease to `unknown` while preserving its
hardware exclusion, original IDs and transition history. It does not requeue
the task or assign the device to another task. There is no forced release API.

Explicit pre-dispatch cancellation can free ownership because the durable
record proves no Engine request was ever admitted. After dispatch, a local API
error or a missing receipt stays unknown; it is not treated as a proven no-op.
Only the original agent/run can settle it. Completion requires the matching
canonical sealed Engine Run/Verdict, closed declared cleanup, and the paired
agent's fresh local read proving that hardware/device is no longer fenced or
held. The Hub validates the submitted original Run identity and cleanup; it
trusts the enrolled machine's attestation rather than claiming an independent
remote physical-device proof. A cancel request does not overwrite the original
Run verdict: a sealed incomplete/failed Run stays failed, with cancellation
recorded separately.

## Archive and notification boundaries

After the original Run is sealed and its device/cleanup ownership has closed,
the paired agent archives its actual `report.get` JSON and the Engine's existing
self-contained report ZIP. It calls `report.export` for that exact Run and
reads `report.exportRead` at the descriptor's consecutive offsets, verifying
each chunk's identity, size, EOF and SHA-256, then the complete ZIP's size/hash.
The existing ZIP contains `report.json`, `manifest.json`, the offline
`index.html`, and the referenced available evidence/rule objects. The agent
checks the embedded original Run and every manifest object hash; it does not
repackage JSON or create a second report format. Unavailable evidence remains
the sealed report's recorded limitation; export does not recreate it.

`result.reportArtifactId` identifies the original JSON;
`result.traceArtifactId` and `result.traceSha256` identify the byte-exact ZIP
uploaded through the existing private `artifacts.put`. The Hub's explicit
`maxArtifactBytes` must accommodate this ZIP (the Engine export contract allows
up to 1 GiB); the current Hub protocol transfers one base64 artifact per RPC,
not a separate streaming upload API. Insufficient Hub capacity, bad/missing
bytes, a foreign Run, or an export failure is recorded as `evidenceFailure`.
The original sealed Run/Verdict and task outcome remain intact.

Before export the agent atomically fsyncs an intent under the explicit
`--state-root/report-archives`. Its identity fixes Hub/team/agent credential
fingerprint/project/task/lease/Run/workspace/frozen definition/Engine socket;
it never stores a bearer token. Only the first durable create winner may send
the recorded export request ID. After a lost reply or process restart the
agent queries `request.status` for that exact original ID. `NOT_FOUND`, an
expired receipt, or an unfinished request stays unconfirmed; none permits a
new export or a Run replay. A lost Hub upload reply is resolved through the
original private `requests.get` receipt.

A canonical export error alone does not prove resource retirement. The agent
consumes the explicit Engine `error.data.reportExport` receipt only for the
original Run. `retired:true` is cleanup proof. `retired:false` with an archive
ID is retained as a failure/cleanup receipt and closed using that exact ID;
it is never treated as a successful ZIP descriptor. Missing, malformed or
foreign-Run metadata remains unconfirmed.

The temporary Engine archive is closed with a separately journaled original
`report.exportClose` request ID. Close loss is resolved only through that ID;
it is never inferred from socket/process exit or replayed. Unconfirmed export
or closure remains in the private journal and appears in `Agent.Diagnostics`
and the CLI's structured stderr `archiveDiagnostics`, even when the task has
already retained its original business outcome. These owned archival diagnostics
do not stop other tasks' dispatch or lease renewal. Corrupt journals, invalid
ownership and failed journal writes remain fatal. Restarting
with the same directory, credentials, socket and deployment mapping reconciles
those resources, including finished tasks. Do not discard that directory or
rotate its identity before unresolved requests have been reconciled. There
is no automatic re-export after expiration and no fake successful archive when
the explicit state directory is absent. All Hub artifact reads still require
the original team/project permission and verify the stored bytes' hash.

The durable outbox contains original task transition snapshots, including an
expired unknown state even after later settlement. It is ready for an explicitly
configured authorized notification consumer. This implementation never calls
WeCom, webhooks, email or any other external notification system.

## Verification and remaining delivery evidence

```sh
go test -race ./internal/hub ./cmd/vilox-hub -count=1
go vet ./internal/hub ./cmd/vilox-hub
```

The tests exercise real HTTP, schema validation, private SQL/file persistence,
two teams/agents, concurrent claims, revoked grants, immutable sources,
expiry/unknown reconciliation, cancellation, byte-exact private archives and a
real loopback subprocess restart. Paired agent tests use real UDS HTTP against
an explicitly isolated Engine-protocol fixture with the production SQLite
Evidence ZIP exporter and the actual Engine SQLite request ledger
(`Store.BeginRequest`, `FinishRequest`, `RequestStatus`). They also kill an actual
agent subprocess after the
original export is committed and recover without redispatch. These checks do
not claim physical-device, business-suite or deployed multi-machine acceptance.
Production TLS deployment, credential operations, authorized WeCom delivery and
distribution/packaging remain separate delivery work. No external service or notification is started by these tests.
