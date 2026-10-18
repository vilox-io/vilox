---
name: vilox-testing
description: 使用 Vilox 在 Android、iOS 或 HarmonyOS 真机与模拟器上规划、探索、执行和回归移动 App 测试，并保留可核查证据。适用于明确需要实际设备验证的移动应用任务；普通咨询、架构讨论、工具比较、文档分析和仅静态代码审查不触发设备测试流程。
---

# Vilox testing

Use the installed Vilox CLI or MCP from the current coding conversation. Vilox is
a general intelligent mobile testing product. Core needs no profile. Use an
explicit `profileId` only when that optional profile appears in `vilox_profiles`.
Bilibili requires its selected distribution, which also contains its business
adapter, Network extension and profile-specific instructions. Those files are
not prerequisites for the default Core installation. Cloud devices are out of scope.

## Entry decision

First distinguish discussion and source analysis from an actual device test.
For product questions, architecture, integration design, tool comparisons and
static review, read the relevant documentation and contracts. Do not run device
readiness checks merely because the conversation mentions Vilox or a mobile App.
Readiness tools are appropriate when the user requests a current environment
inventory or when preparing an authorized device test. Observing another test's
report does not authorize starting or replaying its device actions.

## Device-test workflow

Use `vilox_wireless` (CLI `vilox wireless --file ...`) with explicit `platform`
(`android`, `ios`, `harmony`) to discover, pair, connect or forget. Android is the
legacy default; its pairing and connection ports differ, and its code is never
saved. `connect` selects `transport: "network"` or `"usb"` for iOS/Harmony.
Android USB devices are selected from ordinary inventory. Stable hardware
identity and the selected endpoint/generation are separate; USB/network aliases
for one phone share one input lease. A session freezes its binding. A changed
preference cannot redirect or replay an already-sent request.

iOS requires Apple pairing, Developer Mode, current unlock, signed WDA products
and the exact chosen CoreDevice **and** usbmux route. Network selection must
report a network Apple connection; it never falls back to USB. Discovery and
connection verification do not start WDA. Old unresolved Runner journals still
block a new Runner. WebKit requires the chosen transport to be the only usbmux route for that UDID;
it is checked before and after setup and before DOM mutation. Competing routes
refuse input instead of silently choosing USB. Native WDA independently pins
its selected route with the explicit iproxy transport flag.

Harmony first anchors the existing authorized USB connect key to the system
`bm get --udid` identity. Then explicitly connect an exact TCP endpoint and
verify the same UDID. Later network operation needs no USB. Host connection
management never implicitly calls `tmode`, reboots a device, enables root or
restarts HDC. Unknown TCP targets remain unadmitted. Native operations and cold
cleanup use their original saved binding and recheck its UDID; a new saved
address does not rewrite an old session's resources.

`vilox_helper` (CLI `vilox helper status/install --device ID`) checks or updates
the exact shipped Run. Android system accessibility authorization is separate.
Run shows the actual peer/task and provides local Stop/Disable/Allow controls.
Its stop or expired connection lease rejects further input. Read historical Run
state with `vilox_run_status`; use an existing owned Debug ID for native history.
Native quiescence, local stop, task cancellation and cleanup remain distinct.
For `HARMONY_CAPTURE_STOP_UNCONFIRMED`, keep the original capture and device
lease. Host process/forward absence is not native shutdown. A user may explicitly
choose removal of the first-party `dev.vilox.helper` component; this deletes its
cache and requires reinstalling the selected signed entry and test HAPs.
Only a departed owner with no unknown UI input can use `vilox_harmony_recover`
(CLI `vilox cleanup harmony-helper --file ...`) with exact lease/session/capture
hash and `confirmBundleId`. Preserve the OS package-removal ACK as a separate
proof, never fabricate Runner CLOSED or replay an unknown uninstall. Ordinary
tests and retry suggestions do not authorize this destructive recovery.
For a previously dispatched removal with an unclassified response, explicit
`vilox_harmony_reconcile` (CLI `cleanup harmony-helper-reconcile`) only reads
native terminal evidence. It requires the original immutable request and one
matching package-removal event from a verified platform system receiver, a
reliable native clock and current package absence. Missing/ambiguous evidence
keeps quarantine. The original unknown snapshot remains separate from the new
system-event proof; do not construct a missing HDC acknowledgement or repeat
uninstall to obtain a preferred response.
iOS and Harmony do not claim Android Run's on-phone local Stop controls;
availability follows the native platform capability and Host cancellation.

`vilox_proxy` (CLI `vilox proxy status/start/stop/scene/evidence`) manages the
independent local proxy. UI-only tasks need no proxy. A manual Mock scene can
remain active while the user operates the phone over Wi-Fi without USB, an ADB
connection, Mac window or chat. Computer/network availability and target-App
proxy/CA trust are still required. Tests borrow scoped sessions and restore the
manual configuration. Do not apply a new manual scene over active test sessions.
The phone Run HTTP probe proves only that its selected HTTP proxy answers;
target-App HTTPS trust and actual Mock hits require their own evidence.

An explicitly frozen Project perception policy may supplement a plain exact-text
tap/fill with OCR after a bounded native lookup. IDs, scopes, compound selectors,
count/absence checks and unknown inputs retain their original semantics. Current
shipped OCR is Apple Vision on macOS with platform-specific measured capture geometry.
Use positive same-frame text conditions; do not infer image readiness or absence.
iOS OCR requires a WDA screen capture with matching measured XCTest orientation
and logical/pixel geometry. Harmony OCR requires an independent screen capture
with stable WindowManager orientation/context. A missing source, rotation or
geometry refuses recognition/input; it never supplies a default rotation.

1. Read `vilox_state`, `vilox_profiles`, `vilox_devices` and `vilox_doctor`. Bind the
   exact Project, App ID, platform, Profile and observed device. Never substitute
   another platform or simulator for a requested physical device.
   State retains complete live ownership, cleanup and recovery. Historical arrays
   are summaries: use `history.counts` and `history.pages`, select a `collection`
   and its `nextCursor` to browse, or `collection` and `id` for full saved detail.
   Do not interpret a history page as all saved tests or as a frozen snapshot.
   Doctor v2 defaults to host inventory only. Pass the exact `deviceId` and
   `platform` to read that device's public preparation facts. It creates no
   Driver, forward, device session, prepare/attach or Runner. `observed` settings
   and available products are not native health; `needs_verification` requires
   evidence from the owned execution. Error `nextActions` are suggestions with
   `automatic:false`, not dispatch permission or authority to replay input.
2. Create a reviewed `TestPlan`. Explicit cases do not need a model. Prose
   planning requires the Project's configured model.
   Case `preconditions` and `unresolved` contain unmet blockers: any nonempty
   entry prevents case actions. Put satisfied provenance facts and execution
   constraints in `constraints`, and verify them through fresh runtime bindings
   and receipts. Do not encode an already verified APK hash as an unmet blocker,
   or remove a real unmet prerequisite merely to get a case dispatched.
   For repository tests, collect and run `*.vilox.ts` through `vilox_test`; the
   code API, CLI and MCP all use the same Wright runner and Service. Project
   settings are frozen for the plan/run; later edits apply to future work.
3. When exploration is useful, call `vilox_explore` with explicit device, goal,
   constraints, action/decision budget and timeout. The model may choose one
   allowed semantic action at a time. Its `done` declaration completes an
   exploration trace, not a passing test; reviewed checks are still required.
4. Review the completed `ExplorationTrace`, then call `vilox_freeze` with explicit
   checks. Empty, blocked, unknown or incompletely cleaned exploration cannot be
   frozen.
5. Run the frozen plan through `vilox_run` or compare it with `vilox_regress`.
   For a matrix of already-reviewed Mock inputs, use `vilox_prepare_batch` when
   several plans need the same PB graph, save the immutable Scenarios once, then
   send the complete matrix to `vilox_run_batch` with an explicit `timeoutMs`.
   Reuse the same plan ID when only its bound Scenario changes. Each device runs
   its inputs in order; different devices run concurrently.
   Choose `environmentScope: "batch"` when a reviewed matrix permits sharing
   the environment until the group/batch ends. Equal consecutive settings are
   applied once and verified before each input; changed or absent settings first
   restore the exact originals. Keep the default `run` scope for tests requiring
   restoration after every input. Batch restoration receipts belong to its
   timeline; individual reports explicitly mark borrowed environment ownership.
   Read progress and report links with `vilox_batches` using the active batch ID. Avoid generating
   a new script, opening a Debug session or exporting reports between each fixed
   input. Inspect the resulting reports after the batch. Unknown native outcomes
   or incomplete cleanup stop further dispatch even with `stopOnFailure: false`.
   Preserve all failed, blocked, inconclusive and cleanup outcomes.
   For a stable reviewed regression matrix, prepare once and dispatch it in one
   batch; consolidate exports and independent visual review after execution.
   Use the batch's `phase` and `timings` plus `report_persisted` events to separate
   preparation, device work and report persistence from Agent preparation gaps.
6. Read the `TestReport`, referenced evidence and run events. Report static,
   build, install, device, network and business-oracle proof separately.

Declare the request `purpose` as `capture`, `probe` or `business`. A business
request binds each declared requirement to an exact case and its check IDs.
Read `report.acceptance` separately from the execution verdict: `complete`
proves only the declared requirements after confirmed cleanup. A capture/probe
pass, partial selection or historical pass cannot close the business matrix.

Use `vilox_runtime_bind` (CLI `vilox bind-runtime --file BINDING.json`) to bind
an existing frozen definition to an exact device and runtime route. Pass its
`runtimeBindingId` to `vilox_run` or the prepared batch input (CLI `--binding`).
Read `vilox_runtime_binding` and `vilox_execution_receipt` to verify the frozen
binding and the actual installation, native session and network window. A
binding does not launch, reserve or operate a device. New installations require
a new binding; never relabel an earlier execution receipt.

Use `vilox_inspect` to inspect a live App or generate a starting test. An
`elementId` belongs only to its current observation; retain the generated
Locator and add an explicit expected result before treating recorded actions as
a regression test. `operation: batch` accepts stable Locator steps and resolves
each against the newest observation. A missing/ambiguous target, failed current
expectation, unknown action or budget boundary stops the batch; continue only
from its reported `stoppedAt`, never repeat the completed prefix.

For an existing Debug or Inspector session, `vilox_screen` opens or polls the
cross-platform memory-only screen. Use `pause` before password, PIN, biometric
or other user takeover and wait for the user's completion before `resume`.
Return the current `streamId` with `afterSequence` when polling; sequences belong
to that source and reset on restart. A passive continuous wait can return
`waiting` with `FRAME_WAIT_TIMEOUT` and no frame; keep the same stream/sequence
and request the next frame only while the preview is needed. Never promote the
last received image to a fresh receipt or evidence. A real source failure stops
automatic preview restart; resolve its diagnostic before explicit resume.
Unconfirmed cleanup requires closing the session, not another start. Preview pixels and gesture cursors are
operator context, not test evidence or a verdict. Stop polling when the view is no longer needed; the runtime also expires
an idle stream lease.

Use the ordinary `vilox` command and installed Vilox MCP against the same configured home.
A runtime mismatch requires closing the stale owner and reconnecting; do not
start a second owner in the same home.

## Device execution

Run the owned `dev.vilox.demo` first on Android, iOS and HarmonyOS to verify each
Driver with the same frozen functional contract. Demo success proves the
exercised Demo paths, not the target business App. Real App acceptance uses the
supplied build on the same declared platform and device.

Every action uses current semantic identities and a current observation. A
transport failure is an unknown outcome: inspect evidence and stop; never replay
it automatically. Finish owned debug sessions and verify proxy/device cleanup.

For a planned `observe` action or `vilox_debug` start/attach/observe/act, declare
`request: {tree: {scope: 'app', completeness: 'complete'}, image: 'context'}`
when a complete native tree and a reference image are independently required.
The explicit request overrides the legacy screenshot/tree flags. A context
image verifies foreground and geometry but does not prove tree/image alignment;
read `coverage.image.alignment` and never promote `context-only` to that proof.
Use `image: 'aligned'` for assertions or tools that require matching native tree
and pixels. A changing overlay can legitimately reject alignment without
preventing tree-only semantic operations. Do not hide changing fields or turn a
failed aligned observation into a business pass.

Use `request: {image: 'screen'}` for independent current-foreground pixels used
by visual locating, pixel actions or visual/screenshot assertions. It does not
require a UI tree and returns `device-screen` image authority; `context-only`
reference pixels cannot authorize input. Native absence and exact-count checks
still require their complete declared tree scope. `agent.locate` uses the
independent screen channel, and visual targets are revalidated before dispatch.
For a reviewed native-first target, `Locator.tap` or `Locator.fill` accepts
`visualFallback: {instruction, nativeTimeoutMs}`. This explicit description and
sub-budget share the original action deadline. One native unavailable/not-found
result can use one insight call; ambiguity, foreign foreground and unknown input
never switch to a second dispatch. Visual fill must additionally bind exactly
one readable, non-password native field; unavailable focus/value identity is
blocked rather than blind text input. Secret input never uses visual fallback.

For visible text that native nodes do not expose, explicitly configure the
Apple Vision provider and literal query (`text`, `match`, `minConfidence`).
`screen.text(query, {config}).present({timeoutMs, pollIntervalMs})` asserts positive
text with an immediate first capture, new captures only after a miss and one
original budget for capture, recognition, cleanup and persistence. Zero or
omitted timeout reads once. `screen.texts(queries, {config}).read()` shares one
capture; `.waitFor({timeoutMs, pollIntervalMs})` waits until all 1–32 queries match
the same current capture. These methods return evidence: check `status` or use
an explicit assertion before claiming success. Service/MCP `vilox_screen_text`
accepts `queries`; supplying `pollIntervalMs` enables the bounded condition wait.
Do not union different pages, reuse old frames, infer absence/count/image
loading, or replace native/business checks. Provider failure and unknown cleanup
stop the suffix. OCR requires a macOS Apple Vision host and a measured native
screen capture with the selected platform's orientation and geometry proof.
Android, XCTest and Harmony WindowManager provenance cannot be substituted.

`pendingRecovery.native` includes legacy WDA journals whose old device lease was
released without a remote stop receipt. A `closed` label cannot admit a new
Runner. `vilox_cleanup` can reconcile the exact departed native session, while a
lost stop ACK remains quarantined without sending the stop again. An explicitly
authorized full iPhone reboot is a separate recovery choice: use
`vilox_ios_recover` (CLI `vilox cleanup ios-reboot --file REQUEST.json`) with
the exact current journal hash map and a unique request ID. It retains old
journals and writes separate Apple completion/readback receipts. Do not select
it implicitly from an ordinary test, read-only check or failed startup. After
reboot, verify fresh first unlock and current unlock before preparing WDA. That
receipt proves old Runner termination, not new control readiness or business
success.

If an operator has already rebooted the exact physical iPhone outside Vilox,
use the explicit `vilox_ios_manual_recover` MCP tool (CLI
`vilox cleanup ios-manual-reboot --file REQUEST.json`) only with the exact
current journal hash map, the exact earlier unknown reboot request and
`operatorConfirmedManualReboot: true`. This path never dispatches another
reboot. It rechecks current first unlock, host resource closure and the Apple
device process inventory, preserves the historical journals and writes a
distinct operator-attested receipt. A current boot, an absent PID or a clean
process list without this explicit request is not a recovery proof.

Android supports owned system-proxy capture and Mock. iOS and HarmonyOS require
an explicit Project app-proxy route and a target App configured to use it.
Check the selected route's capability and actual captured traffic; a Demo route
does not prove that a business App supports proxying or TLS interception.
Missing route, trust or traffic evidence remains unsupported or inconclusive.
When several LAN devices use the same listener and Mock content concurrently,
give every platform Project the same host/port and explicit authorization:
`tokenEnv` for proxy credentials, or `allowedClients` listing exact device IPs
when the Apps cannot send proxy authentication. A configured token is always
required, including allowed peers. Each Project has its own exact
`networkRoute.clientIp`, contained in its declared allowlist. Standalone runs
share only equal rules, Schema and Profile. A prepared run batch can activate
different Scenarios per device while keeping its Schema, Profile and listener
configuration fixed. Each activation ACK pins the evidence generation, including
repeated runs of the same Scenario. Vilox
then filters Flow, in-flight counts, completeness and TLS failures by the actual TCP
peer. Never reuse one client IP for two active runs or treat another device's
request as evidence. Without `clientIp`, a fixed listener remains single-run.
For an already registered proxy, set `networkRoute.service` explicitly to
`{kind: 'existing', workerId, storePath}` and verify its current worker identity,
native session protocol 2 and loaded schema hash. Do not fill its occupied port
as a new listener or modify the global Mock/schema. The run borrows only its
exact TCP peer, prepares private rules, activates an acknowledged evidence
window and restores that peer's prior configuration on release. Preserve
pending cleanup when restoration proof is missing; neither an absent PID nor a
successful device close proves network restoration. Flow history is durable
indexed evidence; read an explicit window and request bodies only when needed.
For HarmonyOS set `HDC_HOME` to the selected DevEco SDK's
`openharmony/toolchains` directory. Vilox resolves `$HDC_HOME/hdc` by default;
otherwise it uses `hdc` from `PATH`. The standard macOS DevEco fallback is
`/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc`.
Portable installations should set `HDC_HOME`, and must not silently substitute a
different SDK installation.

## Models

Use the Project's default multimodal GPT or Claude for planner, actor, reviewer
and insight, unless the user explicitly configures role overrides. Supported
primary formats are OpenAI Responses (`openai`), OpenAI Chat Completions
(`openai-chat`) and Anthropic Messages (`anthropic`). Set the actual endpoint,
model ID and `apiKeyEnv`; never copy a credential into a project or report.
Anthropic uses `x-api-key` by default; a compatible gateway can explicitly choose
`authentication: "bearer"`. Vilox does not read another tool's accounts.

Do not require UI-TARS, AutoGLM or another specialist to use image-based testing.
Specialist adapters are explicit optional extensions with their own coordinate
and request contracts. Do not infer API, image support or reasoning settings
from a model name. `reasoningEffort` currently applies only to Responses.

Hard token limits need declared image bounds; hard cost limits also need prices
and an image token or cost ceiling. Preserve missing
or partial provider usage and outstanding reservations in results; never report
an unmetered request as zero cost. The independent reviewer receives current
observation and expectation, without actor history or action tools.

## Proof limits

A build, install, launch, action receipt, Mock hit, screenshot change, empty log,
or successful HTTP response is evidence only. None alone is a business pass.
Missing traffic, failed TLS interception, partial UI trees and unresolved checks
cannot prove absence or success. Model planning and exploration never replace
frozen expected results. Explicit visual checks use an independent reviewer and retain the model method and
evidence; deterministic checks retain their own execution semantics.

## Current execution and diagnostics

Use `vilox_device_capabilities` before native App/system operations; availability is operation-specific. Authored code uses `device.execute` on its existing device lease. Native mutating calls consume the action budget and invalidate replay context. An iOS keyboard dismissal requires an explicitly selected observed `dismissKey`; do not guess a form-submitting key.

Code tests run in owned Node child processes, with separate test and worker fixture lifetimes. `agentCache` can select strict/semantic/fallback/off without editing test source. Semantic replay must preserve exact target/ancestry and observed result anchors; ambiguous or incomplete observations cannot authorize it. An acknowledged action whose result fails validation stops the run, rather than being dispatched again by a model. Planned Agent tasks recheck checkpoints even during replay. Screenshots returned by MCP are native image content.

`Locator.fill` handles bounded long Unicode input through grapheme-safe native
chunks and confirms every prefix; each chunk consumes an action. Do not resend a
prefix after a later chunk fails. For long lists use
`rows.collect({container, start, end, maxPages})`; `coverageVerified: true` requires
both scoped boundaries, complete readable native pages and ordered overlapping
rows that moved after every scroll. It proves only that declared native row range;
reconcile business totals and dataset stability separately. Repeated pages and page-budget stops are incomplete, even if rows were
successfully collected.

Use `agent.query(instruction, zodSchema)` only for read-only structured extraction from the current observation. It uses the insight model role, receives no actor history or action tools, and is parsed again by the original Zod schema in the code worker. A query result is data, not a passing verdict; add an explicit deterministic or visual assertion.

Use `agent.waitFor(expectation, {timeoutMs, intervalMs})` when a declared visual condition may become true asynchronously. Each poll captures a fresh observation and calls the independent reviewer. Do not replace it with repeated actor mutations.

Replace fixed asset/upload sleeps only when a reviewed readiness condition exists.
`Locator.waitFor` and planned `wait_for` accept explicit `failOn` conditions with
an ID, description and Locator: a visible declared error in the selected App ends
the case as failed and preserves its observation. Core never guesses business
error labels. Missing or unreadable evidence is not such a failure; unknown
native work still stops further dispatch. Deadline failures retain the last
Locator diagnostic instead of a zero-budget native read error.
Timed `mock_hit`, `network_count` and `event_count` checks, and authored
`network.expectMock/expectCount/expectEvents`, can wait until captured evidence
proves an explicit positive integer `gte` lower bound. An event check requires
the exact request endpoint, array path, input marker and business fields. Do not
use early-success polling for exact, upper or zero counts; those require a full
declared observation window. Network assertion samples retain evidence IDs and
reject evidence arriving after their budget.

Treat `caseTimeoutMs` and `caseMaxActions` as per-case budgets; retries receive fresh budgets. `suiteTimeoutMs` is optional and has no default. Allocation, setup, user fixture teardown and native cleanup use separate budgets. A timeout stops new dispatch and waiting, but an in-flight native operation retains the device until it settles and cleanup is confirmed.

Use `vilox_report` with `trace: true` for linked evidence. CLI `vilox report ID --output NEW_DIRECTORY` exports a standalone report; `vilox verify-report DIRECTORY` checks its manifest. A benchmark uses a separate expectation manifest with the exact suite source hash. Never infer ground truth from the report being evaluated.

Use `vilox_suites` for persisted target/retry results and `vilox_recordings` to
reopen an Inspector recording after its session closes. Add expected results
before `vilox_recording_run`; recorded actions alone are not a regression test.
Choose `restartApp: true` (CLI `recording run ... --restart`) when replay requires
a cold App launch. Omitting it preserves the existing launch policy; a recording
does not prove that a later App session starts in the recorded initial state.
Use `vilox_state` to inspect active operations, pending cleanup and recovery.
`vilox_cancel` stops new dispatch; `vilox_cleanup` retries owned cleanup or verifies
a departed owner. Never delete a lease or kill an arbitrary recorded PID to make
a device appear free. Recovery releases resources only after identity and
completion are confirmed; unknown in-flight work remains blocked.
