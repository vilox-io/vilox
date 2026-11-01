---
name: vilox-testing
description: 使用 Vilox 在 Android、iOS 或 HarmonyOS 真机与模拟器上规划、探索、执行和回归移动 App 测试，并保留可核查证据。普通咨询、架构讨论、工具比较和静态代码审查不触发设备测试。
---

# Vilox testing

Use the installed `vilox` CLI or `vilox-rune` MCP from the current coding
conversation. The canonical method table is `contracts/schema.json`; Desktop,
CLI and MCP use the same authenticated host. Do not invent old tool aliases,
profiles, migration readers or a second execution path.
MCP exposes semantic tool groups with an `action` and method `params`, rather than
one tool per Engine method. Use `vilox_workspace` with `action: "list"`, then
`action: "select"` and the exact `workspaceId`; selection delegates through
the host's canonical `auth.delegateMcp` method.

## Choose the entry and scope

Discussion and static source work do not require device readiness calls. For an
authorized device test, inspect `vilox engine status`, `vilox devices --refresh true`
and the selected workspace first. Use `vilox help` or `vilox help app`
for actual named command flags. CLI/MCP names are explicit metadata in
`contracts/schema.json`; do not derive aliases from method punctuation.

An unbound MCP connection exposes `vilox_workspace`, `vilox_devices`,
`vilox_app` and the request-status action in `vilox_act`. Read each discovered
tool's action schema; selection adds the authorized project actions. Installing,
launching or terminating an ordinary App uses `device.app.*` directly: no
workspace, test case, manual hold or native UI executor is needed. Select the
exact device. Installation uses a real absolute package path; Engine freezes
and validates the package identity and platform before dispatch. Uninstall
removes that App's data and requires the user's scoped authorization. Existing
manual/test ownership is never preempted. An unknown result retains its
operation ID and ownership; do not repeat the command to guess success.
For ordinary App management only, a human may explicitly choose
`vilox app release-unknown --operation-id ID` after the local source and
all its children have closed and no independent platform transaction remains.
This human-only command is not an MCP tool. It records a separate release
decision and preserves `state=unknown`; `resolution=manually_released` is not
proof of remote completion or cancellation. Never choose it automatically or
apply it to native input/test-session quarantine.

For testing and other project work, read the projects, match the user's intended
App/project, and explicitly select it through `vilox_workspace` with that workspace ID.
If the project is ambiguous, ask before selection. A
successful selection announces the expanded tool/resource lists and locks this
connection to that project; open a new connection to select another. CLI
`--workspace ID` or `VILOX_WORKSPACE` may set the explicit initial scope. MCP
never selects a project from cwd. Its delegated token belongs to one workspace.
Read scope is the project default. Project tools use the canonical `mcpPolicy`
metadata: `mcp.device` permits native control/preparation, `mcp.network` permits
capture/Mock, and `mcp.run` permits draft authoring/collection/try, execution,
cancellation and intelligent verification. `mcp.freeze` separately permits
accepting a fixed version. Mutating domain permissions default to disabled;
permission changes are enforced on every Engine call. New grants require a new
connection. Internal delegation, worker calls and Engine shutdown are not tools.
Codex may author TypeScript/Mock and use `case.save` / `case.tryDraft` directly, or
submit a model-assisted task through `verification.submit`, then follow
`verification.status` / `verification.report` with its verification ID. Use the
actual discovered tool names; neither path grants another domain or interactive
recovery authority.
Human actions remain in Desktop or an interactive CLI. Missing capabilities are
blockers, not permission to call another control stack.

The packaged MCP uses its own `runtime/bin/vilox` and the matching Vilox Studio engine at
`~/Library/Application Support/dev.vilox.studio`. An offline engine does not prevent
MCP initialization or tool discovery; protocol initialization does not start an
Engine. Actual device/project actions can start the matching installed Engine
and return its real readiness or ownership error. Do not redirect to an old Node
entry or alter the existing 8899 service. Keep stdin open until accepted requests
have replied; EOF ends the MCP session and cancels its caller-owned work.

## Bind and prepare the actual device

Read `device.list`, `device.readiness`, `device.diagnostics` and
`device.preparations`. Bind the exact hardware identity, OS, selected transport,
App ID and native runtime. Never substitute a simulator for a requested phone.
System debug trust, device presence, native control, target App and optional network route
are separate facts. USB/network aliases share one physical input owner. There is
no separate Mobile pairing, ticket, approval or status-heartbeat requirement.

`device.prepare` records a complete preparation plan before effects. Android and
Harmony use Vilox Mobile (`dev.vilox.mobile`); iOS uses the XCTest runner identified
by the prepared artifact, not a separate legacy Mobile App. The owned initial test
App is Vilox Demo (`dev.vilox.demo`); iOS and Harmony require matching development signatures.
Do not register certificates/profiles, reboot, uninstall, change accounts or
terminate another producer without the applicable human authorization.

An unknown preparation step is not automatically retried. Keep its durable
ledger and resources. `device.closePreparationResources` is a separate human
operation and closes only confirmed owned resources; it does not establish
that unknown native input or installation work terminated. A disconnected
endpoint, absent process or absent package alone is not terminal evidence.

## Collect, execute and assess

1. Use the runtime-provided author module `@vilox/test`, `vilox.config.ts` and
   `*.vilox.ts`. TypeScript is the only author source; there is no Flow runtime.
   Studio/CLI/MCP may collect or save a reviewed draft
   within their granted scope; `case.freeze` freezes source,
   assets, checks and runtime identity.
2. Check prerequisites before acquiring a device. Build or Vilox Demo execution success
   does not establish business requirements. Start with the exact owned
   Vilox Demo when validating the execution stack.
3. Use `run.start` through `vilox_test_run`, or
   `vilox --workspace ID test --definition HASH --device DEVICE`. Repeat `--device`
   to select more than one device. Multiple devices may run
   concurrently with independent ownership and cancellation. Unknown input on
   one device must not be replayed or redirected to another transport.
4. Exploration uses `explore.start` with an explicit goal. Its completed
   lifecycle is not a passing business test. Review generated checks and drafts
   before freezing regression definitions.
5. Use `run.status`, `run.details`, `report.get` and linked evidence. Distinguish
   source checks, build, signature, installation, device execution, network proof
   and business verdict. Report missing or expired evidence explicitly.

`run.cancel`, `run.cancelDevice` and `manual.stop` stop future dispatch. They do
not prove an in-flight native call terminated. Unknown work retains the fence
and original owner. Preserve failed and interrupted attempts; never delete
state, replay an unknown operation, fabricate terminal receipts or use manual
attestation to release native-input quarantine. The explicit human App-management
release described above is a different decision, not terminal-effect evidence.

## Evidence and handoff

Use observed same-frame targets and source-backed checks. Preview pixels,
operator cursors and model declarations do not independently prove a test.
Unverified native operations remain unavailable until the fixed source/runtime
qualification producers and corresponding host acceptance are complete.

Evidence, traffic and reports preserve original content. Vilox does not redact,
mask, encrypt local data or manage a Keychain secret registry. HTTPS capture CA
installation and trust remain required for TLS capture. Offline reports are sealed
and read-only; never queue control commands while offline.

Network sessions own their listeners, routing, rules and cleanup separately.
UI-only tests need no proxy. Do not touch an existing 8899 service, CA or data.
Phone proxy probes cannot prove target-App TLS trust or actual Mock matching.

`report.export` exports the original report and its available evidence. `report.brief` writes
only a diagnostic handoff under the selected project's `.vilox/briefs`; it does
not modify or automatically repair the target App. End the test with the exact
run/evidence identities, actual verdict, cleanup state and remaining blockers.
