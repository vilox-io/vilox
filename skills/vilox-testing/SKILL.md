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
one tool per Engine method. For ordinary App management, start directly with
`vilox_devices` and `vilox_app`. For project tests, use `vilox_workspace` with
`action: "list"`, then `action: "select"` and the intended `workspaceId`.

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

## CLI 与 MCP 对应

每个 MCP 工具都有同名 CLI 子命令：去掉 `vilox_` 前缀，并把下划线换成连字符。
13 个命令为 `act`、`app`、`assert`、`config`、`devices`、`explore`、
`net-capture`、`net-mock`、`recording`、`screen`、`test-run`、`trace`、
`workspace`。`vilox help` 与 `vilox help <command>` 列出同一份 catalog。

统一用法是 `vilox <command> --json '<arguments>'`，或 `vilox <command> --json @file.json`。
传入对象就是 MCP `tools/call` 的 `arguments`（包含 `action`、`params`，需要时可含
`workspaceId`），CLI 与 MCP 走同一个工具处理函数。成功时 stdout 是该工具返回的
JSON；失败时 stdout 为 `{"error":{"code":...,"message":...}}` 并以非零码退出。
`--workspace ID` / `VILOX_WORKSPACE` 也可作为一次性 CLI 的连接范围。

已有 CLI 命令全部保留。与新命令同名的旧入口（如 `devices`、`app`、`workspace`、
`screen`、`trace`、`config`）在紧跟命令出现 `--json` 时进入 MCP 等价路径，否则保持
原有行为；`vilox test` 仍是采集/执行/报告工作流，`vilox test-run` 是 MCP 等价的一次性
工具。

示例：

```sh
vilox devices --json '{"action":"list","params":{"refresh":true}}'
vilox --workspace WORKSPACE_ID screen --json '{"action":"observe","params":{"holdId":"HOLD_ID"}}'
```

The packaged MCP uses its own `runtime/bin/vilox` and the matching Vilox Studio engine at
`~/Library/Application Support/dev.vilox.studio`. An offline engine does not prevent
MCP initialization or tool discovery; protocol initialization does not start an
Engine. Actual device/project actions can start the matching installed Engine
and return its real readiness or ownership error. Do not redirect to an old Node
entry or alter the existing 8899 service. Keep stdin open until accepted requests
have replied; EOF ends the MCP session and cancels its caller-owned work.

The MCP bundle seeds installation only when no active installation exists. An
existing active runtime belongs to the explicit installer; an old client must
not reinstall its old bundle or stop a newer Engine. Public protocol and schema
checks still apply. After a schema change, reconnect MCP through the coding host
using the installed plugin; an already running old process cannot load new code
in place. Preserve pending request identities instead of resending tools.

## Bind and prepare the actual device

Read `device.list`, `device.readiness` and `device.diagnostics`. Bind the exact
hardware identity, OS, selected transport,
App ID and native runtime. Never substitute a simulator for a requested phone.
System debug trust, device presence, native control, target App and network
capture are separate facts. USB/network aliases share one physical input owner.
There is no separate Mobile pairing, ticket, approval or status-heartbeat
requirement.

`device.prepare` records a complete preparation plan before effects. Android and
Harmony use the installed platform test packages. There is no device VPN or
separately installed Vilox VPN on any platform. Android has one APK
(`dev.vilox.mobile`). iOS has only the XCUITest Runner (`ViloxAutomation`); a
bare xctestrun is not a complete preparation artifact. Harmony has the main HAP
plus the uitest HAP. These components have separate installation, signing and
source identities; the Runner is not a network source. The target App comes
from the explicitly selected workspace; the executor package is separate from
that target. Vilox Lab (`dev.vilox.lab`) validates the execution stack only when
it is the selected App. iOS and Harmony require matching development signatures
for the actual artifacts. Do not register certificates/profiles, reboot,
uninstall, change accounts or terminate another producer without the applicable
human authorization.

运行时 Engine 会自动为每台设备打开固定端口的代理会话：真机（Android、iOS、鸿蒙）监听 Mac 局域网 IP，Android 自动设置，iPhone 真机和鸿蒙真机需在 WLAN 代理里手填一次 Studio 设备页显示的地址；模拟器监听 127.0.0.1，Android 模拟器自动设置并建立反向路由，鸿蒙模拟器建立反向路由但需手填代理，iOS 模拟器使用 Mac 系统代理。A selected test App does not create a per-App
network path. An uninstalled profile, untrusted CA, proxy setting, actual packet
traffic and target App HTTPS acceptance are separate evidence.

Network capture and Mock use one Mac-side HTTP(S) proxy and the single Vilox CA.
The Engine creates the CA at startup. Callers never pass a network-session option
or create network paths. No separate network-session or per-device
network-control RPC exists.

On an Android emulator, the Engine installs the CA silently and sets the system
proxy with `settings put global http_proxy`. On a physical Android device, it
pushes the CA to `Download/vilox-ca.crt`; the user must install it once from
system settings. Missing installation returns
`ANDROID_CA_USER_INSTALL_REQUIRED`. On an iOS simulator, the Engine adds the CA
with `simctl keychain add-root-cert`.

Not capturable: HTTP/3, direct sockets and apps that ignore the system proxy.

Keep reusable test setup when stopping capture. On iPhone, leave the installed
CA profile and Wi-Fi HTTP proxy in place. Removing the profile in Settings
revokes that setup. On Android and Harmony, leave the installed test CA in
place. Stop each session's packet producers and release only its sockets and
controls.

Lab's HTTPS fixture CA verifies its own server; the fixture prepares that
certificate for its upstream connection and the Lab client. Do not ask users to
install the fixture CA in the system. Check the actual request scheme and the
target App's trust result before diagnosing a certificate failure.

An unknown preparation step is not automatically retried. Keep its durable
ledger and resources; closing confirmed owned resources does not establish
that unknown native input or installation work terminated. A disconnected
endpoint, absent process or absent package alone is not terminal evidence.

### Bilibili search capture on a HarmonyOS simulator

For an authorized Bilibili search capture run on the dedicated HarmonyOS
simulator with a Bilibili debug build, open **我的 → 设置 → Debug设置 →
DD调试工具 → MOCK决策值**. Set `ighttp_proxy_enable` to `true` and
`ighttp_check_certs_enable` to `false`. Read back each override with
**查询决策过程**, then relaunch the App before starting the search. Use the
simulator's current network and Vilox's automatic network setup.

These debug overrides let the Bilibili client use the proxy with certificate
checking disabled. Keep the overrides on this dedicated simulator across
runs. Apply them only in this debug simulator scope. Record which search RPC
was captured and which Mock matched. Treat this as capture/Mock evidence and
verify normal CA trust separately with certificate checking enabled.

## Collect, execute and assess

1. Use the runtime-provided author module `@vilox/test`, `vilox.config.ts` and
   `*.vilox.ts`. TypeScript is the only author source; there is no Flow runtime.
   Studio/CLI/MCP may collect or save a reviewed draft
   within their granted scope; `case.freeze` freezes source,
   assets, checks and runtime identity.
2. Check prerequisites before acquiring a device. Build or Vilox Lab execution
   success does not establish business requirements. Business acceptance runs
   against the selected target App with its actual UI and network assertions.
3. Use `run.start` through the selected project's discovered MCP action, or
   `vilox --workspace ID test --definition HASH --coverage android:simulator --device DEVICE`.
   Repeat `--coverage PLATFORM:RUNTIME` to declare generic platform/runtime coverage
   in the fixed denominator; this flag does not pin a target to an exact device.
   platforms are `android`, `ios`, `harmony` and runtimes are `simulator`, `physical`.
   MCP `run.start` requires the same explicit `coverageTargets` array. `--device`
   and project `deviceIds` supply candidate devices, never coverage. Candidates
   may be empty: uncovered cells stay in the denominator and the Run can enter
   `waiting_for_devices`. The CLI emits the `run.started` snapshot
   on stderr before waiting, so its Run ID remains available in another terminal.
   Read `run.status`/`run.details` for current cells and `assignmentRevision`, then
   use `vilox --workspace ID test assign --run-id RUN --expected-assignment-revision REV --assignments '[{"cellId":"CELL","deviceId":"DEVICE"}]'`
   or MCP `run.assign` to assign never-started cells with that exact revision.
   Assignment does not replay an attempt, change coverage, or grant device access;
   stale revisions require a fresh read and explicit decision.
  运行时 Engine 会自动为每台设备打开固定端口的代理会话：真机（Android、iOS、鸿蒙）监听 Mac 局域网 IP，Android 自动设置，iPhone 真机和鸿蒙真机需在 WLAN 代理里手填一次 Studio 设备页显示的地址；模拟器监听 127.0.0.1，Android 模拟器自动设置并建立反向路由，鸿蒙模拟器建立反向路由但需手填代理，iOS 模拟器使用 Mac 系统代理。Multiple devices may run
   concurrently with independent ownership and cancellation. Unknown input on
   one device must not be replayed or redirected to another transport.

   For the Lab, run
   `python3 lab/run.py --engine-socket … --workspace … --device … --entry-point …`;
   see `lab/README.md`. There is no separate Lab preparation script.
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

## System and app dialogs

Workspace policy `systemDialogs` defaults to `accept`. In that mode a UI action
that cannot find its target, or a foreground observation from a recognized
system dialog package, gets one automatic dismissal attempt before the original
action is retried once. Android permission controllers and package installer,
Android ANR (`android` with Wait/等待), iOS SpringBoard Alert, and Harmony
permission manager dialogs are recognized. Only affirmative buttons such as
允许, 仅在使用中允许, Allow, While using, OK, 好, 确定, or ANR 等待/Wait are
tapped. `manual` is honored only when explicitly written into policy; otherwise
normal test execution does not stop for `INTERRUPTION_REQUIRES_MANUAL`.

For App-owned popups, workspace policy can declare rules. Rules are evaluated
first; then the generic safe-modal rule runs:

```json
{
  "policy": {
    "systemDialogs": "accept",
    "autoDismiss": [
      {"app": "tv.danmaku.bili", "selector": {"role": "dialog"}, "tap": "以后再说"}
    ]
  }
}
```

`selector` identifies the popup, `tap` is exact button text or a portable
selector, and `app` is optional. Generic handling requires a dialog/alert/popup/
modal/overlay role or class, or a full-screen floating-window layer, and a safe
button such as 同意, 我知道了, 暂不更新, 稍后, 跳过, 关闭, 取消, 不再提醒,
Not now, Later, Skip, Close or OK; a clickable unlabeled close icon in the
popup's top-right is also allowed.
Handling is not opportunistic: it starts only after a missing-target failure or
with a system package in the foreground. Deny/reject, delete, uninstall, pay,
purchase and similar destructive buttons are never tapped.

Every handling writes one `auto-dismiss-<id>` JSON attachment to the report with
`source` (`system` or `app`), `platform`, popup `package`, `button`, the trigger,
the action receipt, and `before`/`after` observation, screenshot and tree
references. The dismissal target is tapped once; the original action is at most
retried once, and no failed dismissal is replayed.

## Evidence and handoff

Use observed same-frame targets and source-backed checks. Preview pixels,
operator cursors and model declarations do not independently prove a test.
Unverified native operations remain unavailable until the fixed source/runtime
qualification producers and corresponding host acceptance are complete.

Evidence, traffic and reports preserve original content. Vilox does not redact,
mask, encrypt local data or manage a Keychain secret registry. HTTPS capture CA
installation and trust remain required for TLS capture. Offline reports are sealed
and read-only; never queue control commands while offline.

The Engine owns the Mac-side proxy listeners, capture rules and per-device
cleanup. UI-only tests need no proxy. Do not touch an existing 8899 service, CA
or data. Phone proxy probes cannot prove target-App TLS trust or actual Mock
matching.

`report.export` exports the original report and its available evidence. `report.brief` writes
only a diagnostic handoff under the selected project's `.vilox/briefs`; it does
not modify or automatically repair the target App. End the test with the exact
run/evidence identities, actual verdict, cleanup state and remaining blockers.
