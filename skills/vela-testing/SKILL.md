---
name: vela-testing
description: 使用 Vela 在 Android、iOS 或 HarmonyOS 真机与模拟器上规划、探索、执行和回归移动 App 测试，并保留可核查证据。适用于需要实际设备验证的移动应用任务；不用于仅静态代码审查。
---

# Vela testing

Use the installed Vela CLI or MCP from the current coding conversation. Vela is
a general intelligent mobile testing product. Core needs no profile. Use an
explicit `profileId` only when that optional profile appears in `vela_profiles`.
Bilibili requires its selected distribution, which also contains its business
adapter, Network extension and profile-specific instructions. Those files are
not prerequisites for the default Core installation. Cloud devices are out of scope.

## Workflow

1. Read `vela_state`, `vela_profiles`, `vela_devices` and `vela_doctor`. Bind the
   exact Project, App ID, platform, Profile and observed device. Never substitute
   another platform or simulator for a requested physical device.
2. Create a reviewed `TestPlan`. Explicit cases do not need a model. Prose
   planning requires the Project's configured model.
   For repository tests, collect and run `*.vela.ts` through `vela_test`; the
   code API, CLI and MCP all use the same Wright runner and Service. Project
   settings are frozen for the plan/run; later edits apply to future work.
3. When exploration is useful, call `vela_explore` with explicit device, goal,
   constraints, action/decision budget and timeout. The model may choose one
   allowed semantic action at a time. Its `done` declaration completes an
   exploration trace, not a passing test; reviewed checks are still required.
4. Review the completed `ExplorationTrace`, then call `vela_freeze` with explicit
   checks. Empty, blocked, unknown or incompletely cleaned exploration cannot be
   frozen.
5. Run the frozen plan through `vela_run` or compare it with `vela_regress`.
   Preserve all failed, blocked, inconclusive and cleanup outcomes.
6. Read the `TestReport`, referenced evidence and run events. Report static,
   build, install, device, network and business-oracle proof separately.

Use `vela_inspect` to inspect a live App or generate a starting test. An
`elementId` belongs only to its current observation; retain the generated
Locator and add an explicit expected result before treating recorded actions as
a regression test. `operation: batch` accepts stable Locator steps and resolves
each against the newest observation. A missing/ambiguous target, failed current
expectation, unknown action or budget boundary stops the batch; continue only
from its reported `stoppedAt`, never repeat the completed prefix.

For an existing Debug or Inspector session, `vela_screen` opens or polls the
cross-platform memory-only screen. Use `pause` before password, PIN, biometric
or other user takeover and wait for the user's completion before `resume`.
Return the current `streamId` with `afterSequence` when polling; sequences belong
to that source and reset on restart. Preview pixels and gesture cursors are
operator context, not test evidence or a verdict. Stop polling when the view is no longer needed; the runtime also expires
an idle stream lease.

Use the ordinary `vela` command and installed Vela MCP against the same configured home.
A runtime mismatch requires closing the stale owner and reconnecting; do not
start a second owner in the same home.

## Device execution

Run the owned `dev.vela.demo` first on Android, iOS and HarmonyOS to verify each
Driver with the same frozen functional contract. Demo success proves the
exercised Demo paths, not the target business App. Real App acceptance uses the
supplied build on the same declared platform and device.

Every action uses current semantic identities and a current observation. A
transport failure is an unknown outcome: inspect evidence and stop; never replay
it automatically. Finish owned debug sessions and verify proxy/device cleanup.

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
`networkRoute.clientIp`, contained in its declared allowlist. Vela shares only equal rules, Schema and Profile,
then filters Flow, in-flight counts, completeness and TLS failures by the actual TCP
peer. Never reuse one client IP for two active runs or treat another device's
request as evidence. Without `clientIp`, a fixed listener remains single-run.
For HarmonyOS set `HDC_HOME` to the selected DevEco SDK's
`openharmony/toolchains` directory. Vela resolves `$HDC_HOME/hdc` by default;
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
`authentication: "bearer"`. Vela does not read another tool's accounts.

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

Use `vela_device_capabilities` before native App/system operations; availability is operation-specific. Authored code uses `device.execute` on its existing device lease. Native mutating calls consume the action budget and invalidate replay context. An iOS keyboard dismissal requires an explicitly selected observed `dismissKey`; do not guess a form-submitting key.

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

Treat `caseTimeoutMs` and `caseMaxActions` as per-case budgets; retries receive fresh budgets. `suiteTimeoutMs` is optional and has no default. Allocation, setup, user fixture teardown and native cleanup use separate budgets. A timeout stops new dispatch and waiting, but an in-flight native operation retains the device until it settles and cleanup is confirmed.

Use `vela_report` with `trace: true` for linked evidence. CLI `vela report ID --output NEW_DIRECTORY` exports a standalone report; `vela verify-report DIRECTORY` checks its manifest. A benchmark uses a separate expectation manifest with the exact suite source hash. Never infer ground truth from the report being evaluated.

Use `vela_suites` for persisted target/retry results and `vela_recordings` to
reopen an Inspector recording after its session closes. Add expected results
before `vela_recording_run`; recorded actions alone are not a regression test.
Use `vela_state` to inspect active operations, pending cleanup and recovery.
`vela_cancel` stops new dispatch; `vela_cleanup` retries owned cleanup or verifies
a departed owner. Never delete a lease or kill an arbitrary recorded PID to make
a device appear free. Recovery releases resources only after identity and
completion are confirmed; unknown in-flight work remains blocked.
