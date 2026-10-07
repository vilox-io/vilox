---
name: vela-verify
description: 使用 Vela 执行 Android、iOS 或 HarmonyOS 智能测试、探索、冻结、回归与证据核验。通过当前编码会话操作，不自动切换模型或授权账号、发布及 Git 操作。
---

# Vela intelligent mobile testing

Use the installed Vela CLI or MCP from the current coding conversation. Vela is
a general intelligent mobile testing product. Select the exact project profile;
load [Bilibili profile](references/bilibili.md) only for a Bilibili project.

## Workflow

1. Read `vela_state`, `vela_profiles`, `vela_devices` and `vela_doctor`. Bind the
   exact Project, App ID, platform, Profile and observed device. Never substitute
   another platform or simulator for a requested physical device.
2. Create a reviewed `TestPlan`. Explicit cases do not need a model. Prose
   planning requires the Project's configured model.
   For repository tests, collect and run `*.vela.ts` through `vela_test`; the
   code API, CLI and MCP all use the same Wright runner and Service.
3. When exploration is useful, call `vela_explore` with explicit device, goal,
   constraints, action/decision budget and timeout. The model may choose one
   allowed semantic action at a time; it never writes a verdict.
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
a regression test.

Use the ordinary `vela` command and plugin MCP against the same configured home.
A runtime mismatch requires closing the stale owner and reconnecting; do not
start a second owner in the same home.

## Device execution

Run the owned `dev.vela.demo` first on Android, iOS and HarmonyOS to verify each
Driver with the same frozen functional contract. Demo success proves only the
Device layer. Real App acceptance uses the supplied build on the same declared
platform and device.

Every action uses current semantic identities and a current observation. A
transport failure is an unknown outcome: inspect evidence and stop; never replay
it automatically. Finish owned debug sessions and verify proxy/device cleanup.

Android supports owned system-proxy capture and Mock. iOS and HarmonyOS require
an explicit Project app-proxy route and a target App configured to use it.
Check the selected route's capability and actual captured traffic; a Demo route
does not prove that a business App supports proxying or TLS interception.
Missing route, trust or traffic evidence remains unsupported or inconclusive.
For HarmonyOS use only:

`/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc`

## Proof limits

A build, install, launch, action receipt, Mock hit, screenshot change, empty log,
or successful HTTP response is evidence only. None alone is a business pass.
Missing traffic, failed TLS interception, partial UI trees and unresolved checks
cannot prove absence or success. Model planning and exploration never replace
frozen expected results or deterministic verdicts.

## Current execution and diagnostics

Use `vela_device_capabilities` before native App/system operations; availability is operation-specific. Authored code uses `device.execute` on its existing device lease. Native mutating calls consume the action budget and invalidate replay context. An iOS keyboard dismissal requires an explicitly selected observed `dismissKey`; do not guess a form-submitting key.

Code tests run in owned Node child processes, with separate test and worker fixture lifetimes. `agentCache` can select strict/fallback/off without editing test source. Planned Agent tasks recheck checkpoints even during replay. Screenshots returned by MCP are native image content.

Use `agent.query(instruction, zodSchema)` only for read-only structured extraction from the current observation. It uses the insight model role, receives no actor history or action tools, and is parsed again by the original Zod schema in the code worker. A query result is data, not a passing verdict; add an explicit deterministic or visual assertion.

Use `agent.waitFor(expectation, {timeoutMs, intervalMs})` when a declared visual condition may become true asynchronously. Each poll captures a fresh observation and calls the independent reviewer. Do not replace it with repeated actor mutations.

Treat `caseTimeoutMs` and `caseMaxActions` as per-case budgets; retries receive fresh budgets. `suiteTimeoutMs` is optional and has no default. Allocation, setup, user fixture teardown and native cleanup use separate budgets. A timeout stops new dispatch and waiting, but an in-flight native operation retains the device until it settles and cleanup is confirmed.

Use `vela_report` with `trace: true` for linked evidence. CLI `vela report ID --output NEW_DIRECTORY` exports a standalone report; `vela verify-report DIRECTORY` checks its manifest. A benchmark uses a separate expectation manifest with the exact suite source hash. Never infer ground truth from the report being evaluated.
